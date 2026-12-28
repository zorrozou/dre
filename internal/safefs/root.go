// Package safefs implements single-component operations on open job directories.
package safefs

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	c "github.com/zorrozou/dre/internal/contracts"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func Name(s string) bool {
	if s == "" || len(s) > 200 || !filepath.IsLocal(s) || filepath.Base(s) != s || s == "." || s == ".." || strings.ContainsAny(s, "/\\:\x00") {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '.' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

// OutputName permits just the four fixed uppercase delivery names in
// addition to the normal lowercase names. Job records and candidate
// identifiers keep their original, narrower grammar.
func OutputName(s string) bool {
	switch s {
	case c.RawDataFile, c.RawIndexFile, c.RawPartFile, c.RawMapFile:
		return true
	}
	return Name(s)
}
func Temp(r *os.Root) (*os.File, string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return nil, "", err
	}
	name := ".dre-" + hex.EncodeToString(buf[:]) + ".tmp"
	f, e := r.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	return f, name, e
}
func OpenRegular(r *os.Root, name string) (*os.File, error) {
	if !OutputName(name) {
		return nil, c.ErrUnsafe
	}
	st, err := r.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, c.ErrUnsafe
	}
	f, err := r.Open(name)
	if err != nil {
		return nil, err
	}
	here, err := f.Stat()
	if err != nil || !os.SameFile(here, st) {
		f.Close()
		return nil, c.ErrUnsafe
	}
	return f, nil
}
func Absent(r *os.Root, name string) error {
	if !OutputName(name) {
		return c.ErrUnsafe
	}
	_, e := r.Lstat(name)
	if e == nil {
		return c.ErrConflict
	}
	if errors.Is(e, fs.ErrNotExist) {
		return nil
	}
	return e
}
func SyncDir(r *os.Root) error {
	// Windows has no portable directory fsync. File sync and rechecks still apply.
	if runtime.GOOS == "windows" {
		return nil
	}
	f, err := r.Open(".")
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
func Replace(r *os.Root, name string, data []byte) error {
	if !Name(name) {
		return c.ErrUnsafe
	}
	f, tmp, err := Temp(r)
	if err != nil {
		return err
	}
	defer r.Remove(tmp)
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	if err = r.Rename(tmp, name); err != nil {
		return err
	}
	return SyncDir(r)
}
