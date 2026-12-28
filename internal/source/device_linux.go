package source

import (
	"os"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/platform/linux"
)

// BlockMetadata is deliberately separate from Metadata. In particular,
// supplying a block node to the ordinary image path remains an error.
func BlockMetadata(path string) (c.Origin, error) {
	p, st, e := Clean(path)
	if e != nil {
		return c.Origin{}, e
	}
	return describeBlock(p, st)
}

func describeBlock(path string, st os.FileInfo) (c.Origin, error) {
	obs, e := linux.Observe(st, Metadata)
	if e != nil {
		return c.Origin{}, e
	}
	got := describe(path, st)
	got.Size, got.Block = obs.Size, obs.Block
	return got, nil
}
