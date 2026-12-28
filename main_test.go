package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

const id = "11111111-2222-4333-8444-000000000009"

func put(t *testing.T, name, body string, mode os.FileMode) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
	return name
}

type server struct {
	t    *testing.T
	src  string
	log  string
	list string // what virsh lists
}

func newServer(t *testing.T) server {
	d := t.TempDir()
	s := server{t, d + "/unraid", d + "/virsh.log", d + "/list"}
	root, libvirtDir, runtimeDir, settingsFile = d+"/root", d+"/libvirt", d+"/run", d+"/settings.json"
	qemuProgram = d + "/no-qemu"
	virshProgram = put(t, d+"/virsh", `#!/bin/sh
echo "$@" >>`+s.log+`
case "$1 $3" in
"list --name") [ ! -e `+s.list+` ] || cat `+s.list+` ;;
"list --uuid") : ;;
*) [ "$1" = define ] && [ ! -e `+d+`/refuse ] || { echo "error: unsupported" >&2; exit 1; } ;;
esac
`, 0o755)
	ready = func() error { return nil }
	put(t, settingsFile, `{"source":"`+s.src+`"}`, 0o600)
	put(t, root+"/usr/share/qemu/OVMF/OVMF_CODE.fd", "c", 0o644)
	put(t, root+"/usr/share/qemu/OVMF/OVMF_VARS.fd", "vvvv", 0o644)
	put(t, root+"/mnt/c/a.img", "disk", 0o644)
	put(t, s.src+"/qemu/a.xml", `<domain type='kvm'><name>a</name><uuid>`+id+`</uuid><memory>1024</memory>
<os><type arch='x86_64' machine='q35'>hvm</type><loader>/x/OVMF_CODE-pure-efi.fd</loader><nvram>/etc/libvirt/qemu/nvram/`+id+`_VARS-pure-efi.fd</nvram></os>
<devices><disk type='file' device='disk'><source file='/mnt/c/a.img'/></disk><graphics type='vnc' passwd='s3cret'/></devices></domain>`, 0o644)
	put(t, s.src+"/qemu/nvram/"+id+"_VARS-pure-efi.fd", "nnnn", 0o644)
	return s
}

func (s server) calls() string {
	b, err := os.ReadFile(s.log)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		s.t.Fatal(err)
	}
	return string(b)
}

func (s server) plan() *plan {
	s.t.Helper()
	out, err := run([]string{"plan"})
	if err != nil {
		s.t.Fatal(err)
	}
	return out.(*plan)
}

func (s server) imp(w string) outcome {
	s.t.Helper()
	out, err := run([]string{"import", w})
	if err != nil {
		s.t.Fatal(err)
	}
	return out.(map[string]any)["imported"].([]outcome)[0]
}

func vars() string { return libvirtDir + "/qemu/nvram/" + id + "_VARS.fd" }

func TestPlanThenImport(t *testing.T) {
	s := newServer(t)
	p := s.plan()
	if len(p.Machines) != 1 || p.Machines[0].Refused() || p.Machines[0].Digest == "" {
		t.Fatalf("%+v", p.Machines[0].Findings)
	}
	if _, err := os.Stat(vars()); err == nil || strings.Contains(s.calls(), "define") {
		t.Fatal("a look changed something")
	}
	if o := s.imp(id + ":0000000000000000"); !strings.Contains(o.Error, "not the one you saw") || strings.Contains(s.calls(), "define") {
		t.Fatal("another definition than the shown one:", o)
	}
	if o := s.imp(id + ":" + p.Machines[0].Digest); o.Error != "" {
		t.Fatal(o.Error)
	}
	if b, _ := os.ReadFile(vars()); string(b) != "nnnn" {
		t.Error("firmware settings not copied")
	}
	for _, line := range strings.Split(strings.TrimSpace(s.calls()), "\n") {
		if !strings.HasPrefix(line, "list ") && !strings.HasPrefix(line, "define --validate ") {
			t.Error("a call that is not allowed:", line) // nothing starts, nothing gets autostart
		}
	}
	left, _ := filepath.Glob(runtimeDir + "/[rd]*")
	if len(left) != 0 {
		t.Error("left behind:", left)
	}
}

func TestExistingMachineIsNotTouched(t *testing.T) {
	s := newServer(t)
	p := s.plan()
	put(t, s.list, "a\n", 0o644) // libvirt has it, with no file to be seen
	if o := s.imp(id + ":" + p.Machines[0].Digest); !strings.Contains(o.Error, "already has") || strings.Contains(s.calls(), "define") {
		t.Fatal(o)
	}
	put(t, libvirtDir+"/qemu/a.xml", "<domain><name>a</name><uuid>"+id+"</uuid></domain>", 0o600)
	if p := s.plan(); !p.Machines[0].Exists || p.Machines[0].Digest != "" {
		t.Fatalf("%+v", p.Machines[0])
	}
}

func TestRefusedDefinitionLeavesNothing(t *testing.T) {
	s := newServer(t)
	p := s.plan()
	put(t, filepath.Dir(s.log)+"/refuse", "", 0o644)
	if o := s.imp(id + ":" + p.Machines[0].Digest); !strings.Contains(o.Error, "did not take") {
		t.Fatal(o)
	}
	if _, err := os.Stat(vars()); err == nil {
		t.Error("firmware settings stayed behind")
	}
}

func TestSourceIsNotFollowedThroughLinks(t *testing.T) {
	s := newServer(t)
	secret := put(t, filepath.Dir(s.log)+"/secret.xml", "<domain type='kvm'><name>secret</name></domain>", 0o600)
	if err := os.Symlink(secret, s.src+"/qemu/b.xml"); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(s.src+"/qemu/c.xml", 0o600); err != nil {
		t.Fatal(err)
	}
	p := s.plan()
	if len(p.Machines) != 1 || !strings.Contains(strings.Join(p.Notes, "|"), "b.xml is a link") ||
		!strings.Contains(strings.Join(p.Notes, "|"), "c.xml is not a plain file") {
		t.Fatal(len(p.Machines), p.Notes)
	}
	// a link as, or above, the source
	l := filepath.Dir(s.log) + "/link"
	if err := os.Symlink(s.src, l); err != nil {
		t.Fatal(err)
	}
	for _, src := range []string{l, l + "/qemu", "relative/folder", "/not/there"} {
		put(t, settingsFile, `{"source":"`+src+`"}`, 0o600)
		if _, err := run([]string{"plan"}); err == nil {
			t.Error("accepted", src)
		}
	}
}

func TestImageAndBlocked(t *testing.T) {
	s := newServer(t)
	img := put(t, filepath.Dir(s.log)+"/libvirt.img", "image", 0o600)
	put(t, settingsFile, `{"source":"`+img+`"}`, 0o600)
	mountImage = func(f *os.File, dir string) error { return os.CopyFS(dir+"/qemu", os.DirFS(s.src+"/qemu")) }
	ready = func() error { return errors.New("VMs are off") }
	// the made-up mount is plain files, which a real mount point would be too
	p := s.plan()
	if len(p.Machines) != 1 || p.Blocked != "VMs are off" {
		t.Fatalf("%+v", p)
	}
	if _, err := run([]string{"import", id + ":" + p.Machines[0].Digest}); err == nil || strings.Contains(s.calls(), "define") {
		t.Error("imported although VMs are off")
	}
}
