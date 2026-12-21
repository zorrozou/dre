package squashfs

import (
	"bytes"
	"context"
	"fmt"
	"strconv"
	"strings"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/names"
)

type inode struct {
	ref                      uint64
	id, links, parent        uint32
	dir                      bool
	position, length, offset int64
	fragment                 uint32
	blocks                   cursor
}
type entry struct {
	ref  uint64
	id   uint32
	kind uint16
	name string
}

func number(i uint32) string { return strconv.FormatUint(uint64(i), 10) }
func (d *disk) load(ctx context.Context, e entry, parent uint32) (inode, error) {
	x := inode{ref: e.ref}
	if e.ref>>16 >= uint64(d.dirs-d.inodes) || uint16(e.ref) >= pageSize {
		return x, f.ErrCorrupt
	}
	c := cursor{d: d, t: &d.inodeTable, at: d.inodes + int64(e.ref>>16), off: int64(uint16(e.ref))}
	h, err := c.take(ctx, 16)
	if err != nil {
		return x, err
	}
	x.id = u32(h, 12)
	k := u16(h, 0)
	if x.id == 0 || x.id > d.count || e.id != 0 && x.id != e.id || u16(h, 4) >= d.idCount || u16(h, 6) >= d.idCount ||
		k != e.kind && k != e.kind+7 {
		return x, f.ErrCorrupt
	}
	if d.export != -1 {
		r, err := d.record(ctx, &d.lookup, x.id-1, 8)
		if err != nil {
			return x, err
		}
		if le.Uint64(r) != e.ref {
			return x, f.ErrCorrupt
		}
	}
	n := int64(16)
	if k == 8 {
		n = 24
	} else if k == 9 {
		n = 40
	}
	b, err := c.take(ctx, n)
	if err != nil {
		return x, err
	}
	x.dir = e.kind == 1
	switch k {
	case 1:
		x.position = int64(u32(b, 0))
		x.links = u32(b, 4)
		x.length = int64(u16(b, 8))
		x.offset = int64(u16(b, 10))
		x.parent = u32(b, 12)
	case 8:
		x.links = u32(b, 0)
		x.length = int64(u32(b, 4))
		x.position = int64(u32(b, 8))
		x.parent = u32(b, 12)
		x.offset = int64(u16(b, 18))
	case 2:
		x.position = int64(u32(b, 0))
		x.fragment = u32(b, 4)
		x.offset = int64(u32(b, 8))
		x.length = int64(u32(b, 12))
		x.links = 1
	case 9:
		x.position = i64(b, 0)
		x.length = i64(b, 8)
		x.links = u32(b, 24)
		x.fragment = u32(b, 28)
		x.offset = int64(u32(b, 32))
		if i64(b, 16) < 0 || i64(b, 16) > x.length {
			return x, f.ErrCorrupt
		}
	default:
		return x, f.ErrCorrupt
	}
	if x.links == 0 || x.position < 0 || x.length < 0 {
		return x, f.ErrCorrupt
	}
	if x.dir {
		if parent != 0 && x.parent != parent || x.length < 3 || x.offset >= pageSize || x.position > d.used-d.dirs {
			return x, f.ErrCorrupt
		}
		x.length -= 3 // '.' and '..' are synthesized by the kernel.
	} else {
		x.blocks = c
		if x.fragment != noFrag && (x.fragment >= d.fragments || x.length%d.block == 0 || x.offset > d.block-x.length%d.block) {
			return x, f.ErrCorrupt
		}
	}
	return x, nil
}

func parseDirectory(data []byte, count uint32) ([]entry, error) {
	var out []entry
	var last string
	for len(data) > 0 {
		if len(data) < 12 || u32(data, 0) >= 256 {
			return nil, f.ErrCorrupt
		}
		n, start, base := int(u32(data, 0))+1, uint64(u32(data, 4)), int64(u32(data, 8))
		data = data[12:]
		if len(out)+n > maxNodes {
			return nil, f.ErrBudget
		}
		for range n {
			if len(data) < 8 {
				return nil, f.ErrCorrupt
			}
			off := u16(data, 0)
			id := base + int64(int16(u16(data, 2)))
			kind := u16(data, 4)
			l := int(u16(data, 6)) + 1
			data = data[8:]
			if id < 1 || id > int64(count) || off >= pageSize || kind == 0 || kind > 7 || l > 256 || l > len(data) || bytes.IndexByte(data[:l], 0) >= 0 {
				return nil, f.ErrCorrupt
			}
			name := string(data[:l])
			data = data[l:]
			if name == "." || name == ".." || strings.Contains(name, "/") || name <= last {
				return nil, f.ErrCorrupt
			}
			last = name
			out = append(out, entry{ref: start<<16 | uint64(off), id: uint32(id), kind: kind, name: name})
		}
	}
	return out, nil
}

type file struct {
	inode
	paths []f.Link
}
type scanner struct {
	*disk
	files  []*file
	issues []f.Finding
}

func (s *scanner) note(ref uint64, why string) {
	if len(s.issues) < 64 {
		s.issues = append(s.issues, f.Finding{Check: "squashfs metadata", Result: "unavailable", Reason: fmt.Sprintf("inode reference %x: %s", ref, why)})
	}
}
func (s *scanner) walk(ctx context.Context) error {
	root, err := s.load(ctx, entry{ref: s.root, kind: 1}, 0)
	if err != nil {
		return err
	}
	type dir struct {
		inode
		path  names.Path
		depth int
	}
	queue := []dir{{inode: root}}
	objects := map[uint32]*file{root.id: {inode: root}}
	var links int
	var total, namesBytes int64
	for i := 0; i < len(queue); i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		current := queue[i]
		if current.length == 0 {
			continue
		}
		total += current.length
		if current.depth >= 256 || total > 64<<20 || current.length > 16<<20 {
			return f.ErrBudget
		}
		c := cursor{d: s.disk, t: &s.dirTable, at: s.dirs + current.position, off: current.offset}
		data, err := c.take(ctx, current.length)
		var children []entry
		if err == nil {
			children, err = parseDirectory(data, s.count)
		}
		if err != nil {
			if !damaged(err) {
				return err
			}
			s.note(current.ref, "directory incomplete or out of order")
			continue
		}
		links += len(children)
		if links > maxNodes {
			return f.ErrBudget
		}
		for _, e := range children {
			if err := ctx.Err(); err != nil {
				return err
			}
			if e.kind > 2 {
				continue
			} // Never resolve device nodes or symlinks.
			path, ok := current.path.Child(e.name)
			if !ok {
				s.note(e.ref, "name exceeds path bounds")
				continue
			}
			namesBytes += int64(len(path.String()) + len(path.Original().Hex))
			if namesBytes > 64<<20 {
				return f.ErrBudget
			}
			item := objects[e.id]
			if item != nil {
				// Duplicate directories, conflicting inode numbers or an excess link
				// invalidate the graph. Avoid preserving the first path as trustworthy.
				if item.dir || e.kind != 2 || item.ref != e.ref || uint32(len(item.paths)) >= item.links {
					s.files = nil
					s.note(e.ref, "contradictory identity, link count or directory cycle")
					return nil
				}
			} else {
				x, err := s.load(ctx, e, current.id)
				if err != nil {
					if !damaged(err) {
						return err
					}
					s.note(e.ref, "invalid inode or conflicting name reference")
					continue
				}
				item = &file{inode: x}
				objects[x.id] = item
				if x.dir {
					queue = append(queue, dir{x, path, current.depth + 1})
					continue
				}
				s.files = append(s.files, item)
			}
			if len(item.paths) >= 1024 {
				return f.ErrBudget
			}
			item.paths = append(item.paths, f.Named(f.Link{Parent: number(current.id), Visibility: f.Visible, Proven: true, Reason: "ordered directory and verified inode reference"}, path))
		}
	}
	return nil
}
