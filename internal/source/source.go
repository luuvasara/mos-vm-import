// Package source takes a private copy of the few small files a conversion
// needs out of a folder or a libvirt.img that somebody copied from Unraid.
// The source is only read, and nothing is opened through a symbolic link. Disk
// images of machines are never touched.
package source

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"vmimport/internal/vm"
)

// Limits of what is copied.
const (
	maxDefinitions = 100
	maxEntries     = 1000
	maxFile        = 8 << 20
	maxTotal       = 64 << 20
	maxLevels      = 4
)

type copier struct {
	total int64
	notes []string
}

const openFlags = syscall.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_NONBLOCK | syscall.O_CLOEXEC

func named(fd int) *os.File { return os.NewFile(uintptr(fd), fmt.Sprintf("/proc/self/fd/%d", fd)) }

func openAt(dir *os.File, name string, flags int) (*os.File, error) {
	fd, err := syscall.Openat(int(dir.Fd()), name, openFlags|flags, 0)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: err}
	}
	return named(fd), nil
}

// Open opens a file or folder by its full path, through no link at all.
func Open(path string) (*os.File, error) {
	if !filepath.IsAbs(path) {
		return nil, fmt.Errorf("%q is not a full path; give one that starts with /, ex. /mnt/POOL/appdata/unraid/libvirt.img", path)
	}
	fd, err := syscall.Open("/", openFlags|syscall.O_DIRECTORY, 0)
	if err != nil {
		return nil, err
	}
	f := named(fd)
	parts := strings.Split(strings.Trim(filepath.Clean(path), "/"), "/")
	for i, p := range parts {
		if p == "" {
			continue
		}
		flags := 0
		if i < len(parts)-1 {
			flags = syscall.O_DIRECTORY
		}
		next, err := openAt(f, p, flags)
		f.Close()
		if errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.ENOTDIR) {
			return nil, fmt.Errorf("%s: %q on the way is a link or not a folder; give the real path, ex. /mnt/disk1/... (readlink -f shows it)", path, p)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		f = next
	}
	return f, nil
}

func entries(dir *os.File) ([]fs.DirEntry, error) {
	es, err := dir.ReadDir(maxEntries + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if len(es) > maxEntries {
		return nil, fmt.Errorf("a folder of the source has more than %d entries; this is not libvirt's folder", maxEntries)
	}
	return es, nil
}

// sub opens a folder below dir; nil without error when there is none.
func (c *copier) sub(dir *os.File, names ...string) (*os.File, error) {
	cur := dir
	for _, n := range names {
		next, err := openAt(cur, n, syscall.O_DIRECTORY)
		if cur != dir {
			cur.Close()
		}
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return nil, nil
		case errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.ENOTDIR):
			c.notes = append(c.notes, n+" in the source is a link or not a folder and was not read")
			return nil, nil
		case err != nil:
			return nil, err
		}
		cur = next
	}
	return cur, nil
}

// file copies one plain file, at most limit bytes of it.
func (c *copier) file(dir *os.File, name, to string, limit int64) error {
	f, err := openAt(dir, name, 0)
	if errors.Is(err, syscall.ELOOP) {
		c.notes = append(c.notes, name+" is a link and was not read")
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	s, err := f.Stat()
	if err != nil {
		return err
	}
	if !s.Mode().IsRegular() {
		c.notes = append(c.notes, name+" is not a plain file and was not read")
		return nil
	}
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, io.LimitReader(f, limit))
	if c.total += n; c.total > maxTotal {
		err = errors.Join(err, fmt.Errorf("the definitions and firmware files are more than %d MiB", maxTotal>>20))
	}
	return errors.Join(err, out.Close())
}

// tree copies a folder of small files. A file that is too large is left out:
// the conversion then says it is not there.
func (c *copier) tree(dir *os.File, to string, level int) error {
	if level > maxLevels {
		return errors.New("the source is nested deeper than libvirt's folder is")
	}
	if err := os.MkdirAll(to, 0o700); err != nil {
		return err
	}
	es, err := entries(dir)
	if err != nil {
		return err
	}
	for _, e := range es {
		switch {
		case e.IsDir():
			s, err := c.sub(dir, e.Name())
			if err != nil {
				return err
			}
			if s == nil {
				continue
			}
			err = c.tree(s, filepath.Join(to, e.Name()), level+1)
			s.Close()
			if err != nil {
				return err
			}
		case !e.Type().IsRegular():
			c.notes = append(c.notes, e.Name()+" is not a plain file and was not read")
		default:
			if i, err := e.Info(); err == nil && i.Size() > maxFile {
				c.notes = append(c.notes, fmt.Sprintf("%s is larger than %d MiB and was not read", e.Name(), maxFile>>20))
				continue
			}
			if err := c.file(dir, e.Name(), filepath.Join(to, e.Name()), maxFile); err != nil {
				return err
			}
		}
	}
	return nil
}

// folder copies what belongs to the definitions of one folder.
func (c *copier) folder(dir *os.File, to string) (int, error) {
	es, err := entries(dir)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, e := range es {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".xml") {
			continue
		}
		if n++; n > maxDefinitions {
			return n, fmt.Errorf("more than %d definitions", maxDefinitions)
		}
		if err := os.MkdirAll(to, 0o700); err != nil {
			return n, err
		}
		// one byte more than allowed, so that the conversion refuses it with the reason
		if err := c.file(dir, e.Name(), filepath.Join(to, e.Name()), vm.MaxDefinition+1); err != nil {
			return n, err
		}
	}
	if n == 0 {
		return 0, nil
	}
	for _, p := range [][]string{{"nvram"}, {"swtpm", "tpm-states"}, {"swtpm-localca", "tpm-states"}} {
		s, err := c.sub(dir, p...)
		if err != nil {
			return n, err
		}
		if s == nil {
			continue
		}
		err = c.tree(s, filepath.Join(to, filepath.Join(p...)), 0)
		s.Close()
		if err != nil {
			return n, err
		}
	}
	// only the names of the autostart links matter
	a, err := c.sub(dir, "autostart")
	if err != nil || a == nil {
		return n, err
	}
	defer a.Close()
	links, err := entries(a)
	if err != nil {
		return n, err
	}
	if err := os.MkdirAll(filepath.Join(to, "autostart"), 0o700); err != nil {
		return n, err
	}
	for _, e := range links {
		if err := os.WriteFile(filepath.Join(to, "autostart", e.Name()), nil, 0o600); err != nil {
			return n, err
		}
	}
	return n, nil
}

// Copy puts what a conversion needs from src into the empty folder to: src is
// libvirt's folder (with qemu/ inside), its qemu folder, or any folder of
// definitions. notes say what was not read.
func Copy(src *os.File, to string) (notes []string, err error) {
	c := &copier{}
	q, err := c.sub(src, "qemu")
	if err != nil {
		return nil, err
	}
	if q != nil {
		defer q.Close()
		if _, err := c.folder(q, filepath.Join(to, "qemu")); err != nil {
			return nil, err
		}
	}
	if _, err := os.Stat(filepath.Join(to, "qemu")); err != nil {
		if _, err := src.Seek(0, io.SeekStart); err != nil {
			return nil, err
		}
		if _, err := c.folder(src, to); err != nil {
			return nil, err
		}
	}
	return c.notes, nil
}

// Mount mounts a libvirt.img read only at the empty folder dir. The loop device
// is read only too, so nothing can write to the image, and it goes away with
// the mount.
func Mount(image *os.File, dir string) error {
	run := func(extra *os.File, name string, args ...string) (string, error) {
		cmd := exec.Command(name, args...)
		if extra != nil {
			cmd.ExtraFiles = []*os.File{extra}
		}
		var stderr strings.Builder
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			err = fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(stderr.String()))
		}
		return strings.TrimSpace(string(out)), err
	}
	dev, err := run(image, "losetup", "--read-only", "--find", "--show", "/proc/self/fd/3")
	if err != nil {
		return err
	}
	// after a mount this only marks the device to be freed at unmount
	defer run(nil, "losetup", "--detach", dev)
	kind, err := run(nil, "blkid", "--probe", "--match-tag", "TYPE", "--output", "value", dev)
	if err != nil {
		return fmt.Errorf("no file system found in the image; Unraid's libvirt.img is one (%w)", err)
	}
	// without replaying a log: an image copied from a running server has one
	options := map[string][]string{"btrfs": {"", "rescue=nologreplay"}, "ext4": {"noload"}, "xfs": {"norecovery,nouuid"}}[kind]
	if options == nil {
		return fmt.Errorf("the image holds a %q file system; btrfs, xfs and ext4 are read", kind)
	}
	for _, o := range options {
		if o != "" {
			o = "," + o
		}
		if _, err = run(nil, "mount", "-t", kind, "-o", "ro,nosuid,nodev,noexec"+o, dev, dir); err == nil {
			return nil
		}
	}
	return err
}
