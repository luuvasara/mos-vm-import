package vm

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Folder converts every definition of a folder: either a folder of *.xml files
// or a copy of libvirt's folder, with them in qemu/. defined is the folder of
// the definitions this machine already has ("" or missing: none); a machine
// with the same name or uuid there is refused, nothing is overwritten.
func Folder(dir, defined string, o Options) ([]*Result, error) {
	base := dir
	files, err := definitions(filepath.Join(dir, "qemu"))
	if err != nil {
		return nil, err
	}
	if len(files) > 0 {
		base = filepath.Join(dir, "qemu")
	} else if files, err = definitions(dir); err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("no definition (*.xml) in %s or %s/qemu; on Unraid they are inside libvirt.img", dir, dir)
	}
	taken := map[string]string{} // name or uuid -> where
	if defined != "" {
		have, err := definitions(defined)
		if err != nil {
			return nil, err
		}
		for _, f := range have {
			b, err := os.ReadFile(f) // libvirt's own files
			if err != nil {
				return nil, err
			}
			d, err := parse(b)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", f, err)
			}
			taken["name "+d.get("name").text()] = f
			taken["uuid "+strings.ToLower(d.get("uuid").text())] = f
		}
	}
	var out []*Result
	for _, f := range files {
		r := Convert(f, base, o)
		for _, key := range []string{"name " + r.Name, "uuid " + strings.ToLower(r.UUID)} {
			if strings.HasSuffix(key, " ") {
				continue
			}
			if where, ok := taken[key]; ok {
				r.add(Refused, key+" is already in "+where, "an existing definition is never overwritten")
				r.XML = nil
				r.Exists = defined != "" && strings.HasPrefix(where, defined+string(filepath.Separator))
				break
			}
		}
		taken["name "+r.Name] = f
		taken["uuid "+strings.ToLower(r.UUID)] = f
		out = append(out, r)
	}
	return out, nil
}

// definitions lists *.xml without a pattern, so that any folder name works.
func definitions(dir string) ([]string, error) {
	es, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range es {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".xml") {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	sort.Strings(out)
	return out, nil
}

// CopyFirmware puts firmware settings and TPM state into the libvirt folder.
// Nothing that exists is overwritten: all places are looked at first. undo
// removes what this call made, and only that; on an error it has been done.
func CopyFirmware(r *Result, libvirt string) (undo func() error, err error) {
	var made []string
	undo = func() error {
		var errs []error
		for _, p := range made {
			errs = append(errs, os.RemoveAll(p))
		}
		return errors.Join(errs...)
	}
	for _, c := range r.Copies {
		p := filepath.Join(libvirt, c.To)
		if _, err := os.Lstat(p); !errors.Is(err, fs.ErrNotExist) {
			if err == nil {
				return nil, fmt.Errorf("%s is already there and is not overwritten; if it is left over from a machine that was removed, delete it and import again", p)
			}
			return nil, err
		}
	}
	for _, c := range r.Copies {
		p := filepath.Join(libvirt, c.To)
		made = append(made, p)
		if err := copyState(c.From, p); err != nil {
			return nil, errors.Join(err, undo())
		}
	}
	return undo, nil
}

func create(to string, from io.Reader, mode fs.FileMode) error {
	f, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, from)
	return errors.Join(err, f.Sync(), f.Close())
}

// copyState copies a small file or folder of files; links and devices are
// refused.
func copyState(from, to string) error {
	if err := os.MkdirAll(filepath.Dir(to), 0o711); err != nil {
		return err
	}
	return filepath.WalkDir(from, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(from, p)
		if err != nil {
			return err
		}
		dst := filepath.Join(to, rel)
		info, err := e.Info()
		if err != nil {
			return err
		}
		switch {
		case e.IsDir():
			return os.Mkdir(dst, info.Mode().Perm())
		case !e.Type().IsRegular():
			return fmt.Errorf("%s is not a plain file", p)
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		return create(dst, f, info.Mode().Perm())
	})
}
