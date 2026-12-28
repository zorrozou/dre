package source

import (
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/platform/linux"
	"os"
)

// Retain only a transient identity for comparing aliases of a complete
// file-backed loop. The backing path stays out of job reports.
func backingFile(st os.FileInfo, o c.Origin) (os.FileInfo, error) {
	var fi os.FileInfo
	obs, e := linux.Observe(st, func(path string) (c.Origin, error) {
		p, v, e := Clean(path)
		if e != nil {
			return c.Origin{}, e
		}
		if !v.Mode().IsRegular() || v.Size() <= 0 {
			return c.Origin{}, c.ErrUnsafe
		}
		fi = v
		return describe(p, v), nil
	})
	if e != nil {
		return nil, e
	}
	if obs.Block != o.Block || obs.Size != o.Size {
		return nil, c.ErrIdentity
	}
	return fi, nil
}
