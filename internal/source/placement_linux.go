package source

import (
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/platform/linux"
)

func filesystem(path string, image bool) (string, error) {
	p, fi, e := Clean(path)
	if e != nil {
		return "", e
	}
	if p != path || image && !fi.Mode().IsRegular() || !image && !fi.IsDir() {
		return "", c.ErrUnsafe
	}
	return linux.Filesystem(p, fi)
}

// BlockPlacement checks both writable roots against every input device.
// Ordinary-image plans retain their existing path and object checks.
func BlockPlacement(origins []c.Origin, work, output string) (string, error) {
	var inputs, outputs []string
	for _, o := range origins {
		if o.Block == (c.BlockIdentity{}) {
			continue
		}
		got, e := BlockMetadata(o.Path)
		if e != nil {
			return "", e
		}
		got.ID, got.Role = o.ID, o.Role
		if got != o {
			return "", c.ErrIdentity
		}
		inputs = append(inputs, o.Block.Number)
	}
	if len(inputs) == 0 {
		return "", nil
	}
	roots := []string{work}
	if output != "" {
		roots = append(roots, output)
	}
	for _, dir := range roots {
		id, e := filesystem(dir, false)
		if e != nil {
			return "", e
		}
		outputs = append(outputs, id)
	}
	return linux.Placement(inputs, outputs, func(path string) (string, error) { return filesystem(path, true) })
}
