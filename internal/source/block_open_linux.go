//go:build linux && (amd64 || arm64)

package source

import (
	"os"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/platform/linux"
)

func sameBlock(path string, st os.FileInfo, want c.Origin) bool {
	got, e := describeBlock(path, st)
	if e != nil {
		return false
	}
	got.ID, got.Role = want.ID, want.Role
	return got == want
}

func openBlock(path string, st os.FileInfo, want c.Origin) (*File, error) {
	if !sameBlock(path, st, want) {
		return nil, c.ErrIdentity
	}
	h, e := linux.OpenExclusive(path, st)
	if e != nil {
		return nil, e
	}
	f := &File{h, want}
	if e = f.Check(); e != nil {
		h.Close()
		return nil, e
	}
	return f, nil
}

func (f *File) checkBlock(path string, st os.FileInfo) error {
	if !sameBlock(path, st, f.id) {
		return c.ErrIdentity
	}
	return linux.CheckDescriptor(f.f, f.id)
}
