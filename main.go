// mos-vm-import turns Unraid's virtual machine definitions into MOS's form and
// defines them. It never starts a machine, never turns on autostart, never
// changes an existing machine and never opens a disk image.
//
//	mos-vm-import plan                  show what would happen (JSON)
//	mos-vm-import import UUID:DIGEST... define these machines of the last look
//
// The folder or libvirt.img and the choices are in the plugin's settings. An
// error is JSON on stderr with exit code 1: MOS hands its page the stderr of a
// failed command, not the stdout.
package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"vmimport/internal/source"
	"vmimport/internal/vm"
)

// The places the program uses; tests point them elsewhere.
var (
	settingsFile = "/boot/optional/plugins/vm-import/settings.json"
	runtimeDir   = "/run/mos-vm-import"
	libvirtDir   = "/etc/libvirt"
	root         = "/"
	virshProgram = "virsh"
	qemuProgram  = "/usr/bin/qemu-system-x86_64"
	mountImage   = source.Mount
)

type change struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type settings struct {
	Source     string   `json:"source"`
	Nets       []change `json:"nets"`
	Paths      []change `json:"paths"`
	DropShares bool     `json:"drop_shares"`
}

type machine struct {
	*vm.Result
	// Digest names the definition that was shown; only that one is imported.
	Digest string `json:"digest,omitempty"`
}

type plan struct {
	Source   string    `json:"source"`
	Machines []machine `json:"machines"`
	Bridges  []string  `json:"bridges"`
	// Blocked says why nothing can be imported now, empty when it can.
	Blocked string   `json:"blocked"`
	Notes   []string `json:"notes"`
}

type outcome struct {
	Name  string `json:"name"`
	UUID  string `json:"uuid"`
	Error string `json:"error,omitempty"`
}

func readSettings() (s settings, err error) {
	b, err := os.ReadFile(settingsFile)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return s, err
	}
	if err == nil {
		if err := json.Unmarshal(b, &s); err != nil {
			return s, fmt.Errorf("the plugin's settings are not readable: %w", err)
		}
	}
	if s.Source = strings.TrimSpace(s.Source); s.Source == "" {
		return s, errors.New("no source set: give the folder or libvirt.img you copied from Unraid, ex. /mnt/POOL/appdata/unraid/libvirt.img")
	}
	return s, nil
}

func virsh(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, virshProgram, args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		err = fmt.Errorf("virsh %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return string(out), err
}

// known are the names and uuids libvirt has now.
func known() (names, uuids []string, err error) {
	n, err := virsh("list", "--all", "--name")
	if err != nil {
		return nil, nil, err
	}
	u, err := virsh("list", "--all", "--uuid")
	if err != nil {
		return nil, nil, err
	}
	return strings.Fields(n), strings.Fields(strings.ToLower(u)), nil
}

// ready says that MOS's VM service runs and keeps its folder on a pool. Without
// that /etc/libvirt is in memory and a machine would be gone at the next start.
var ready = func() error {
	b, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return err
	}
	for line := range strings.Lines(string(b)) {
		if f := strings.Fields(line); len(f) > 4 && f[4] == libvirtDir {
			if _, _, err := known(); err != nil {
				return fmt.Errorf("the VM service does not answer; start it under Settings, VM (%w)", err)
			}
			return nil
		}
	}
	return errors.New("virtual machines are not switched on: enable them under Settings, VM, and choose a folder on a pool, ex. /mnt/nvme/system/vm")
}

func bridges() []string {
	out := []string{}
	es, _ := os.ReadDir(filepath.Join(root, "sys/class/net")) // without it there are none to offer
	for _, e := range es {
		if s, err := os.Stat(filepath.Join(root, "sys/class/net", e.Name(), "bridge")); err == nil && s.IsDir() {
			out = append(out, e.Name())
		}
	}
	return out
}

// machineTypes reads the list of "qemu-system-x86_64 -machine help".
func machineTypes(r io.Reader) []string {
	var out []string
	for s := bufio.NewScanner(r); s.Scan(); {
		if f := strings.Fields(s.Text()); len(f) > 1 && strings.HasPrefix(f[0], "pc-") {
			out = append(out, f[0])
		}
	}
	return out
}

func options(s settings) vm.Options {
	o := vm.Options{Target: root, Bridges: bridges(), CPUs: runtime.NumCPU(), DropShares: s.DropShares,
		Nets: map[string]string{}, Paths: map[string]string{}}
	for _, c := range s.Nets {
		if c.From != "" && c.To != "" {
			o.Nets[c.From] = c.To
		}
	}
	for _, c := range s.Paths {
		// a path into a definition: only a full one makes sense
		if filepath.IsAbs(c.From) && filepath.IsAbs(c.To) {
			o.Paths[c.From] = filepath.Clean(c.To)
		}
	}
	if b, err := os.ReadFile("/proc/meminfo"); err == nil {
		for l := range strings.Lines(string(b)) {
			if f := strings.Fields(l); len(f) > 1 && f[0] == "MemTotal:" {
				kib, _ := strconv.ParseUint(f[1], 10, 64)
				o.Memory = kib >> 10
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, qemuProgram, "-machine", "help").Output()
	if err == nil {
		o.Machines = machineTypes(strings.NewReader(string(out)))
	} // without the list each old machine type is marked "check"
	return o
}

// lock keeps one run at a time and clears what a killed run left.
func lock() (*os.File, error) {
	if err := os.MkdirAll(runtimeDir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(runtimeDir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.New("another look or import is running; wait a moment and try again")
	}
	old, err := filepath.Glob(filepath.Join(runtimeDir, "run-*"))
	if err != nil {
		return nil, err
	}
	for _, d := range old {
		remove(d)
	}
	return f, nil
}

// remove takes a run folder away. What is still mounted is left alone.
func remove(dir string) {
	mnt := filepath.Join(dir, "mnt")
	err := syscall.Unmount(mnt, syscall.MNT_DETACH)
	if err != nil && !errors.Is(err, syscall.EINVAL) && !errors.Is(err, syscall.ENOENT) && !errors.Is(err, syscall.EPERM) {
		fmt.Fprintln(os.Stderr, "mos-vm-import: unmount:", err)
		return
	}
	if err := os.Remove(mnt); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return // not empty: still mounted
	}
	os.RemoveAll(dir)
}

// look converts the source. done removes the private copy.
func look(s settings, o vm.Options) (rs []*vm.Result, notes []string, done func(), err error) {
	run, err := os.MkdirTemp(runtimeDir, "run-")
	if err != nil {
		return nil, nil, nil, err
	}
	// a failure returns a nil done, so the clean-up keeps its own name for it
	clean := func() { remove(run) }
	done = clean
	defer func() {
		if err != nil {
			clean()
		}
	}()
	src, err := source.Open(s.Source)
	if err != nil {
		return nil, nil, nil, err
	}
	defer src.Close()
	info, err := src.Stat()
	if err != nil {
		return nil, nil, nil, err
	}
	if info.Mode().IsRegular() {
		mnt := filepath.Join(run, "mnt")
		if err := os.Mkdir(mnt, 0o700); err != nil {
			return nil, nil, nil, err
		}
		if err := mountImage(src, mnt); err != nil {
			return nil, nil, nil, fmt.Errorf("%s: %w. It must be a copy of libvirt.img", s.Source, err)
		}
		if src, err = source.Open(mnt); err != nil {
			return nil, nil, nil, err
		}
		defer src.Close()
	} else if !info.IsDir() {
		return nil, nil, nil, fmt.Errorf("%s is neither a folder nor a file", s.Source)
	}
	snap := filepath.Join(run, "copy")
	if err := os.Mkdir(snap, 0o700); err != nil {
		return nil, nil, nil, err
	}
	if notes, err = source.Copy(src, snap); err != nil {
		return nil, nil, nil, err
	}
	// The image is no longer needed. Unmounting now also covers a run that is killed later.
	if info.Mode().IsRegular() {
		src.Close()
		err := syscall.Unmount(filepath.Join(run, "mnt"), 0)
		if err != nil && !errors.Is(err, syscall.EINVAL) && !errors.Is(err, syscall.EPERM) {
			notes = append(notes, "the image is still mounted ("+err.Error()+"); it is unmounted at the next look")
		}
	}
	rs, err = vm.Folder(snap, filepath.Join(libvirtDir, "qemu"), o)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("%s: %s", s.Source, strings.ReplaceAll(err.Error(), snap, "the source"))
	}
	return rs, notes, done, nil
}

func digest(r *vm.Result) string {
	if r.XML == nil {
		return ""
	}
	h := sha256.Sum256(r.XML)
	return hex.EncodeToString(h[:8])
}

func doPlan(s settings) (*plan, error) {
	o := options(s)
	rs, notes, done, err := look(s, o)
	if err != nil {
		return nil, err
	}
	defer done()
	p := &plan{Source: s.Source, Bridges: o.Bridges, Machines: []machine{}, Notes: append([]string{}, notes...)}
	if err := ready(); err != nil {
		p.Blocked = err.Error()
	}
	for _, r := range rs {
		r.File = filepath.Base(r.File)
		p.Machines = append(p.Machines, machine{r, digest(r)})
	}
	return p, nil
}

// define makes one machine. What it copied is removed again when libvirt does
// not take the definition.
func define(r *vm.Result) error {
	names, uuids, err := known()
	if err != nil {
		return err
	}
	// virsh define replaces a machine with the same name and uuid: look first
	if slices.Contains(names, r.Name) || slices.Contains(uuids, strings.ToLower(r.UUID)) {
		return errors.New("this server already has a machine with this name or uuid; it is not changed")
	}
	f, err := os.CreateTemp(runtimeDir, "define-*.xml") // may hold the screen's password; mode 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(r.XML)
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	undo, err := vm.CopyFirmware(r, libvirtDir)
	if err != nil {
		return err
	}
	if _, err := virsh("define", "--validate", f.Name()); err != nil {
		return errors.Join(fmt.Errorf("libvirt did not take the definition, nothing was added: %w", err), undo())
	}
	return nil
}

func doImport(s settings, wanted []string) ([]outcome, error) {
	if len(wanted) == 0 {
		return nil, errors.New("no machine chosen; usage: mos-vm-import import UUID:DIGEST...")
	}
	if err := ready(); err != nil {
		return nil, err
	}
	rs, _, done, err := look(s, options(s))
	if err != nil {
		return nil, err
	}
	defer done()
	out := []outcome{}
	for _, w := range wanted {
		uuid, sum, _ := strings.Cut(w, ":")
		o := outcome{Name: uuid, UUID: uuid}
		i := slices.IndexFunc(rs, func(r *vm.Result) bool { return r.UUID == uuid && !r.Refused() })
		switch {
		case i < 0:
			o.Error = "not imported: it is not in the source, something is in the way, or it is here already. Look again"
		case digest(rs[i]) != sum:
			o.Name = rs[i].Name
			o.Error = "not imported: the definition is not the one you saw. Look again"
		default:
			o.Name = rs[i].Name
			if err := define(rs[i]); err != nil {
				o.Error = err.Error()
			}
		}
		out = append(out, o)
	}
	return out, nil
}

func run(args []string) (any, error) {
	if len(args) == 0 || args[0] != "plan" && args[0] != "import" {
		return nil, errors.New("usage: mos-vm-import plan | import UUID:DIGEST...")
	}
	s, err := readSettings()
	if err != nil {
		return nil, err
	}
	l, err := lock()
	if err != nil {
		return nil, err
	}
	defer l.Close()
	if args[0] == "plan" {
		return doPlan(s)
	}
	out, err := doImport(s, args[1:])
	return map[string]any{"imported": out}, err
}

func main() {
	out, err := run(os.Args[1:])
	if err == nil {
		err = json.NewEncoder(os.Stdout).Encode(out)
	}
	if err != nil {
		json.NewEncoder(os.Stderr).Encode(map[string]string{"error": err.Error()})
		os.Exit(1)
	}
}
