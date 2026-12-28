package source

import (
	"fmt"
	"os"

	c "github.com/zorrozou/dre/internal/contracts"
)

// InputMetadata never auto-detects a block device. Both single inputs and
// individual members of a storage graph require the same explicit choice.
func InputMetadata(path string, device bool) (c.Origin, error) {
	if !device {
		return Metadata(path)
	}
	if !BlockSupported() {
		return c.Origin{}, fmt.Errorf("%w: block input unavailable for this host", c.ErrUnsafe)
	}
	return BlockMetadata(path)
}

type location struct {
	disk string
	file os.FileInfo
	span c.Span
}

func (x location) overlaps(y location) bool {
	same := x.disk != "" && x.disk == y.disk || x.file != nil && y.file != nil && os.SameFile(x.file, y.file)
	return same && x.span.Offset < y.span.End() && y.span.Offset < x.span.End()
}

func locate(o c.Origin) (location, error) {
	path, st, e := Clean(o.Path)
	if e != nil {
		return location{}, e
	}
	if o.Block == (c.BlockIdentity{}) {
		if !st.Mode().IsRegular() || !sameOrigin(path, st, o) {
			return location{}, c.ErrIdentity
		}
		return location{file: st, span: c.Span{Length: o.Size}}, nil
	}
	if path != o.Path {
		return location{}, c.ErrIdentity
	}
	got, e := BlockMetadata(path)
	if e != nil {
		return location{}, e
	}
	got.ID, got.Role = o.ID, o.Role
	if got != o {
		return location{}, c.ErrIdentity
	}
	fi, e := backingFile(st, o)
	if e != nil {
		return location{}, e
	}
	return location{disk: o.Block.Disk, file: fi, span: c.Span{Offset: o.Block.Start, Length: o.Size}}, nil
}

// Distinct rejects duplicate inputs before activation. Even when a caller
// selects disjoint subranges of one node, the node itself can be opened
// exclusively only once. Reuse one member through slice views instead.
func Distinct(origins []c.Origin) error {
	seen := make([]location, 0, len(origins))
	for _, o := range origins {
		cur, e := locate(o)
		if e != nil {
			return e
		}
		for j, prev := range seen {
			if prev.overlaps(cur) {
				return fmt.Errorf("%w: members %s and %s overlap one source", c.ErrGrant, origins[j].ID, o.ID)
			}
		}
		seen = append(seen, cur)
	}
	return nil
}
