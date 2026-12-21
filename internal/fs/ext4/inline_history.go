package ext4

import (
	"context"
	"fmt"
	"strconv"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	ver "github.com/zorrozou/dre/pkg/history"
	"github.com/zorrozou/dre/pkg/names"
)

// The inline name table and the containing file may have been committed
// separately. Only join them inside one verified transaction window.
type lifetime struct {
	generation uint32
	birth      [8]byte
	hasBirth   bool
}

func identity(in inode) lifetime {
	v := lifetime{generation: in.gen}
	if len(in.bytes) >= 152 && u16(in.bytes, 128) >= 24 {
		v.birth = [8]byte(in.bytes[144:152])
		v.hasBirth = v.birth != ([8]byte{})
	}
	return v
}
func (a lifetime) matches(b inode) bool {
	return (a.hasBirth || a.generation != 0) && a == identity(b)
}

type inlineDir struct {
	dir    directory
	offset int64
	id     lifetime
}
type inlineHint struct {
	location *inlineDir
	block    uint64
	order    int
	name     string
}

func (s *scanner) rememberInline(dir directory, in inode) {
	if !s.d.metadata || in.flags&(encryptedFlag|extentFlag) != 0 || u32(in.bytes, 40) != dir.parent {
		return
	}
	if s.inlineDirs == nil {
		s.inlineDirs = map[uint64][]inlineDir{}
	}
	block := uint64(in.loc / s.d.block)
	s.inlineDirs[block] = append(s.inlineDirs[block], inlineDir{dir: dir, offset: in.loc % s.d.block, id: identity(in)})
}

type inlineEntry struct {
	id   uint32
	name string
}

// The 56 bytes after the parent ID and the system.data value are two
// independent record areas. A live record may not straddle them. Directory
// slack is never a committed link, even if it resembles a complete record.
func (d *disk) committedInline(dir *inlineDir, page []byte) []inlineEntry {
	i := dir.offset
	if d.inodeSize < 128 || i < 0 || i > int64(len(page))-d.inodeSize {
		return nil
	}
	in, e := d.decodeInode(int64(dir.dir.num), i, page[i:i+d.inodeSize])
	if e != nil || in.kind != modeDir || in.links == 0 || in.dtime != 0 || in.flags&(inlineFlag|extentFlag|encryptedFlag) != inlineFlag || !dir.id.matches(in) || u32(in.bytes, 40) != dir.dir.parent {
		return nil
	}
	off, n, e := inline(in)
	if e != nil || in.size != 60+n {
		return nil
	}
	areas := [][]byte{in.bytes[44:100]}
	if n > 0 {
		areas = append(areas, in.bytes[off:off+n])
	}
	var rows []inlineEntry
	seen := map[string]bool{}
	for _, b := range areas {
		for len(b) > 0 {
			id, step, name, ok := d.entry(b)
			if !ok || int64(id) > d.inodes {
				return nil
			}
			if id != 0 {
				if seen[name] {
					return nil
				}
				seen[name] = true
				if _, ok := (names.Path{}).Child(name); !ok {
					return nil
				}
				if !d.filetype || b[7] <= 1 {
					rows = append(rows, inlineEntry{id, name})
				}
			}
			b = b[step:]
		}
	}
	return rows
}

// Index relevant inode-table pages once, in a deterministic order. Store
// only the component, not an expanded path for every retained transaction.
// The version index still includes damaged or repurposed directory pages,
// so they prevent falling back to an older, more convenient name.
func (s *scanner) indexInline(ctx context.Context, h *history) error {
	if h.hints != nil {
		return nil
	}
	if e := h.buildPages(ctx, s.d.id); e != nil {
		return e
	}
	hints := map[uint32][]inlineHint{}
	count := 0
	for order, tx := range h.index.Transactions {
		for _, ref := range tx.Blocks {
			if e := ctx.Err(); e != nil {
				return e
			}
			dirs := s.inlineDirs[ref.Target]
			if len(dirs) == 0 {
				continue
			}
			page, _, e := h.read(ctx, ref, s.d.block)
			if e != nil {
				return e
			}
			for i := range dirs {
				loc := &dirs[i]
				for _, row := range s.d.committedInline(loc, page) {
					if count >= 1<<18 {
						// A limit on optional names must not discard proven content.
						h.hints = map[uint32][]inlineHint{}
						h.nameLimit = true
						return nil
					}
					hints[row.id] = append(hints[row.id], inlineHint{loc, ref.Target, order, row.name})
					count++
				}
			}
		}
	}
	h.hints = hints
	return nil
}

func (s *scanner) inlineLinks(ctx context.Context, h *history, now inode, order int, out []f.Link) ([]f.Link, error) {
	if len(s.inlineDirs) == 0 || len(out) >= 1024 {
		return out, nil
	}
	if e := s.indexInline(ctx, h); e != nil {
		return nil, e
	}
	when := ver.Stamp{Timeline: h.timeline, Order: h.stamp(order).Order}
	for _, hint := range h.hints[now.num] {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		if hint.order < order || h.blocked(hint.block, order) {
			continue
		}
		parent, e := h.pages.At(ctx, hint.block, when)
		if e != nil {
			return nil, e
		}
		if parent.State != ver.Present || parent.Order != h.stamp(hint.order).Order {
			continue
		}
		if hint.order != order {
			// The directory entry has no child generation. Require a
			// matching live inode as of that earlier name before using it.
			at := ver.Stamp{Timeline: h.timeline, Order: parent.Order}
			child, e := h.pages.At(ctx, uint64(now.loc/s.d.block), at)
			if e != nil {
				return nil, e
			}
			if child.State != ver.Present {
				continue
			}
			b, _, e := h.read(ctx, child.Value, s.d.block)
			if e != nil {
				return nil, e
			}
			shift := now.loc % s.d.block
			old, e := s.d.decodeInode(int64(now.num), shift, b[shift:shift+s.d.inodeSize])
			if e != nil || old.kind != modeFile || old.links == 0 || old.dtime != 0 || !identity(now).matches(old) {
				continue
			}
		}
		p := hint.location.dir
		path, ok := p.path.Child(hint.name)
		if !ok {
			continue
		}
		seq := h.index.Transactions[hint.order].Sequence
		reason := fmt.Sprintf("inline directory inode %d at transaction %d, journal block %d, historical ancestors not proven", p.num, seq, parent.Value.LogBlock)
		out = append(out, f.Named(f.Link{Parent: strconv.FormatUint(uint64(p.num), 10), Visibility: f.Deleted, Reason: reason}, path))
		if len(out) >= 1024 {
			break
		}
	}
	return out, nil
}
