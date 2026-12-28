//go:build !linux

package source

import (
	c "github.com/zorrozou/dre/internal/contracts"
	"os"
)

func backingFile(os.FileInfo, c.Origin) (os.FileInfo, error) { return nil, c.ErrUnsafe }
