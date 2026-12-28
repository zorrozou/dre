// Package source binds a read-only file and isolated existing directories to a plan.
package source

import (
	"errors"
	"fmt"
	c "github.com/zorrozou/dre/internal/contracts"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
)

// Clean never follows a link intentionally, including in ancestor directories.
func Clean(path string) (string, fs.FileInfo, error) {
	if path == "" || strings.IndexByte(path, 0) >= 0 {
		return "", nil, c.ErrUnsafe
	}
	for _, name := range strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == '\\' }) {
		if name == ".." {
			return "", nil, c.ErrUnsafe
		}
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", nil, err
	}
	head := filepath.VolumeName(abs) + string(filepath.Separator)
	rest := abs[len(head):]
	var fi fs.FileInfo
	if rest == "" {
		return "", nil, c.ErrUnsafe
	}
	for _, name := range strings.Split(rest, string(filepath.Separator)) {
		head = filepath.Join(head, name)
		fi, err = os.Lstat(head)
		if err != nil {
			return "", nil, err
		}
		if fi.Mode()&fs.ModeSymlink != 0 {
			return "", nil, fmt.Errorf("%w: symbolic link in path", c.ErrUnsafe)
		}
	}
	return abs, fi, nil
}

func object(fi fs.FileInfo, dir bool) string {
	// Use the operating system's file identity, never directory mtimes (which
	// change when creating job directories). File handles are rechecked on open.
	st := reflect.ValueOf(fi.Sys())
	if st.Kind() == reflect.Pointer && !st.IsNil() {
		st = st.Elem()
	}
	out := runtime.GOOS
	if st.Kind() == reflect.Struct {
		names := []string{"Dev", "Ino", "CreationTime"}
		if !dir {
			names = append(names, "Ctim", "Ctimespec")
		}
		for _, name := range names {
			v := st.FieldByName(name)
			if v.IsValid() && v.CanInterface() {
				out += fmt.Sprintf(";%s=%v", name, v.Interface())
			}
		}
	}
	return out
}

// Unchanged compares two observations of the same ordinary file,
// including the change stamp when the platform exposes one.
func Unchanged(a, b fs.FileInfo) bool {
	return a != nil && b != nil && a.Mode().IsRegular() && b.Mode().IsRegular() && os.SameFile(a, b) && a.Mode() == b.Mode() && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime()) && object(a, false) == object(b, false)
}

// StableObject omits mutable metadata so an interrupted new file can be
// recognized while its size and change time are still evolving.
func StableObject(fi fs.FileInfo) string { return object(fi, true) }

func describe(path string, f fs.FileInfo) c.Origin {
	return c.Origin{ID: "src-0", Role: "data", Path: path, Size: f.Size(), ModifiedNS: f.ModTime().UnixNano(), Object: object(f, false)}
}

// Metadata does not open or read the source.
func Metadata(path string) (c.Origin, error) {
	p, f, err := Clean(path)
	if err != nil {
		return c.Origin{}, err
	}
	if !f.Mode().IsRegular() || f.Size() <= 0 {
		return c.Origin{}, fmt.Errorf("%w: expected nonempty regular image", c.ErrUnsafe)
	}
	return describe(p, f), nil
}
func Directory(path string) (string, string, error) {
	p, f, err := Clean(path)
	if err != nil {
		return "", "", err
	}
	if !f.IsDir() {
		return "", "", c.ErrUnsafe
	}
	return p, object(f, true), nil
}
func Inside(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && filepath.IsLocal(rel)
}

type File struct {
	f  *os.File
	id c.Origin
}

func sameOrigin(path string, st fs.FileInfo, want c.Origin) bool {
	got := describe(path, st)
	got.ID, got.Role = want.ID, want.Role
	return got == want
}
func Open(want c.Origin) (*File, error) {
	p, st, err := Clean(want.Path)
	if err != nil {
		return nil, err
	}
	if want.Block != (c.BlockIdentity{}) {
		return openBlock(p, st, want)
	}
	if !st.Mode().IsRegular() || !sameOrigin(p, st, want) {
		return nil, c.ErrIdentity
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	got, err := f.Stat()
	if err != nil || !os.SameFile(st, got) || !sameOrigin(p, got, want) {
		f.Close()
		return nil, c.ErrIdentity
	}
	return &File{f, want}, nil
}
func (f *File) Check() error {
	st, err := f.f.Stat()
	if err != nil {
		return err
	}
	p, v, err := Clean(f.id.Path)
	if err != nil || !os.SameFile(st, v) {
		return c.ErrIdentity
	}
	if f.id.Block != (c.BlockIdentity{}) {
		return f.checkBlock(p, st)
	}
	if !sameOrigin(p, st, f.id) {
		return c.ErrIdentity
	}
	return nil
}
func (f *File) ReadAt(b []byte, off int64) (int, error) {
	if off < 0 || off > f.id.Size || int64(len(b)) > f.id.Size-off {
		return 0, c.ErrRange
	}
	return f.f.ReadAt(b, off)
}
func (f *File) Close() error { return f.f.Close() }

func OpenRoot(dir, expected string) (*os.Root, error) {
	abs, fi, err := Clean(dir)
	if err != nil {
		return nil, err
	}
	if abs != dir || !fi.IsDir() || object(fi, true) != expected {
		return nil, c.ErrIdentity
	}
	r, err := os.OpenRoot(abs)
	if err != nil {
		return nil, err
	}
	cur, err := r.Stat(".")
	if err != nil || !os.SameFile(fi, cur) {
		r.Close()
		return nil, c.ErrIdentity
	}
	return r, nil
}

// Subdir confines the job to one child of the opened root.
func Subdir(root *os.Root, name string, create bool) (*os.Root, error) {
	if !filepath.IsLocal(name) || filepath.Base(name) != name || name == "." {
		return nil, c.ErrUnsafe
	}
	if create {
		if err := root.Mkdir(name, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
	}
	fi, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !fi.IsDir() || fi.Mode()&fs.ModeSymlink != 0 {
		return nil, c.ErrUnsafe
	}
	r, err := root.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	now, err := r.Stat(".")
	if err != nil || !os.SameFile(fi, now) {
		r.Close()
		return nil, c.ErrUnsafe
	}
	return r, nil
}
