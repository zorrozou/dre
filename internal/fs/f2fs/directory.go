package f2fs

import (
	"context"
	"strings"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type child struct {
	id   uint32
	kind byte
	name string
}

// Directory slot bitmaps use low bits first, unlike the checkpoint and
// segment maps. A long name occupies adjacent eight-byte slots.
func appendDirectory(out []child, data []byte) ([]child, error) {
	n := len(data) * 8 / (19*8 + 1)
	if n < 2 || len(data) > blockSize {
		return nil, f.ErrCorrupt
	}
	slots := len(data) - 19*n
	names := len(data) - 8*n
	used := func(i int) bool { return data[i/8]&(1<<(i%8)) != 0 }
	for i := 0; i < n; {
		if !used(i) {
			i++
			continue
		}
		b := data[slots+i*11:]
		size := int(u16(b, 8))
		width := (size + 7) / 8
		if size == 0 || size > 255 || width > n-i || u32(b, 4) < 3 || b[10] < 1 || b[10] > 7 {
			return nil, f.ErrCorrupt
		}
		for j := i + 1; j < i+width; j++ {
			if !used(j) {
				return nil, f.ErrCorrupt
			}
		}
		name := string(data[names+i*8 : names+i*8+size])
		if strings.ContainsAny(name, "/\x00") {
			return nil, f.ErrCorrupt
		}
		if len(out) >= maxNodes {
			return nil, f.ErrBudget
		}
		out = append(out, child{u32(b, 4), b[10], name})
		i += width
	}
	return out, nil
}
func (c *checkpoint) directory(ctx context.Context, x inode, parent uint32) ([]child, error) {
	if x.kind != 4 || x.size <= 0 || x.b[3]&16 != 0 {
		return nil, f.ErrCorrupt
	}
	var out []child
	var e error
	if x.b[3]&4 != 0 {
		if x.size != int64(x.limit-x.start-4) {
			return nil, f.ErrCorrupt
		}
		out, e = appendDirectory(nil, x.b[x.start+4:x.limit])
		if e != nil {
			return nil, e
		}
	} else {
		if x.size > 64<<20 || x.size%blockSize != 0 {
			return nil, f.ErrCorrupt
		}
		runs, e := c.runs(ctx, x)
		if e != nil {
			return nil, e
		}
		for _, r := range runs {
			if r.State == f.Zero {
				continue
			}
			if r.State != f.Data {
				return nil, f.ErrGap
			}
			for n := int64(0); n < r.Length; n += blockSize {
				b, e := c.read(ctx, uint32((r.Physical+n)/blockSize))
				if e != nil {
					return nil, e
				}
				out, e = appendDirectory(out, b)
				if e != nil {
					return nil, e
				}
			}
		}
	}
	seen := map[string]bool{}
	children := out[:0]
	for _, entry := range out {
		if seen[entry.name] {
			return nil, f.ErrCorrupt
		}
		seen[entry.name] = true
		switch entry.name {
		case ".":
			if entry.id != x.id || entry.kind != 2 {
				return nil, f.ErrCorrupt
			}
		case "..":
			if entry.id != parent || entry.kind != 2 {
				return nil, f.ErrCorrupt
			}
		default:
			children = append(children, entry)
		}
	}
	if !seen["."] || !seen[".."] {
		return nil, f.ErrCorrupt
	}
	return children, nil
}
