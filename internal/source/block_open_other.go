//go:build !linux || (!amd64 && !arm64)

package source

import (
	c "github.com/zorrozou/dre/internal/contracts"
	"os"
)

func openBlock(string, os.FileInfo, c.Origin) (*File, error) { return nil, c.ErrUnsafe }
func (f *File) checkBlock(string, os.FileInfo) error         { return c.ErrUnsafe }
