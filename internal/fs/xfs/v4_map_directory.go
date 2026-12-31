package xfs

import (
	"context"
	"crypto/sha256"
	"fmt"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Collect addresses from the original ownership walk, never from a
// subsequent unverified mapping. This evidence is private until all
// allocation groups have balanced and all map blocks have been reread.
type v4DirMap struct {
	records []byte
	pages   []f.DirectoryMapPage
}

func (m *v4DirMap) remember(at int64, b []byte) error {
	if len(m.pages) >= 64 {
		return f.ErrBudget
	}
	m.pages = append(m.pages, f.DirectoryMapPage{
		Span:   f.Span{Offset: at, Length: int64(len(b))},
		SHA256: fmt.Sprintf("%x", sha256.Sum256(b)),
	})
	return nil
}

// The on-disk root lives in the already rechecked inode. Verify every
// external page, including unused bytes, before dereferencing any extent.
// Do not follow a pointer from a page that changed between the two reads.
func (m *v4DirMap) recheck(ctx context.Context, d *disk, count uint64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if m == nil || count < 2 || count > v4DirectoryExtents || uint64(len(m.records)) != count*16 || len(m.pages) == 0 || len(m.pages) > 64 || d.block < 512 {
		return f.ErrCorrupt
	}
	for _, p := range m.pages {
		if err := ctx.Err(); err != nil {
			return err
		}
		if p.Offset <= 0 || p.Offset%d.block != 0 || p.Length != d.block || p.Offset/d.block >= d.blocks {
			return f.ErrCorrupt
		}
		raw, e := d.read(ctx, p.Offset, d.block)
		if e != nil {
			return e
		}
		if fmt.Sprintf("%x", sha256.Sum256(raw)) != p.SHA256 {
			return f.ErrCorrupt
		}
	}
	return ctx.Err()
}
