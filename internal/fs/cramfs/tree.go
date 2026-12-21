package cramfs

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"strconv"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/names"
	u "github.com/zorrozou/dre/pkg/usage"
)

const (
	folder  = 0x4000
	regular = 0x8000
	symlink = 0xa000
)

type inode struct {
	at, start, size int64
	kind            uint32
	width           int
}

// A C bitfield is allocated from the other end of each 32-bit word
// on big-endian images. Swapping the words alone gives wrong names.
func (d *disk) unpack(b []byte, at int64) inode {
	a := d.order.Uint32(b)
	n := d.order.Uint32(b[4:])
	p := d.order.Uint32(b[8:])
	if d.order == binary.BigEndian {
		return inode{at: at, start: int64(p&0x3ffffff) * 4, size: int64(n >> 8), kind: (a >> 16) & 0xf000, width: int(p>>26) * 4}
	}
	return inode{at: at, start: int64(p>>6) * 4, size: int64(n & 0xffffff), kind: a & 0xf000, width: int(p&63) * 4}
}

func (d *disk) claim(at, length int64) error {
	span := f.Span{Offset: at, Length: length}
	if !(f.Span{Length: d.size}).Contains(span) {
		return f.ErrCorrupt
	}
	d.claims = append(d.claims, u.Claim{Member: d.m.ID, Span: span})
	return nil
}

type entry struct {
	inode
	parent int64
	path   names.Path
}

func (d *disk) walk(ctx context.Context) ([]entry, error) {
	queue := []entry{{inode: d.root}}
	seen := f.NewWalkGuard(maxFiles)
	total := uint32(1)
	bytesLeft := int64(d.files) * 264
	pathsLeft := 32 << 20
	var order []entry
	if e := d.claim(0, d.root.start); e != nil {
		return nil, e
	}
	for i := 0; i < len(queue); i++ {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		dir := queue[i]
		if dir.size == 0 {
			if i > 0 && dir.start != 0 {
				return nil, f.ErrCorrupt
			}
			continue
		}
		if dir.size > bytesLeft || dir.size%4 != 0 || dir.start < d.root.start {
			return nil, f.ErrCorrupt
		}
		bytesLeft -= dir.size
		if e := seen.Visit(uint64(dir.start)); e != nil {
			return nil, e
		}
		if e := d.claim(dir.start, dir.size); e != nil {
			return nil, e
		}
		b, e := d.exact(ctx, dir.start, dir.size)
		if e != nil {
			return nil, e
		}
		used := make(map[string]bool)
		var prior string
		for off := 0; off < len(b); {
			if e := ctx.Err(); e != nil {
				return nil, e
			}
			if len(b)-off < 16 || total >= d.files {
				return nil, f.ErrCorrupt
			}
			n := d.unpack(b[off:], dir.start+int64(off))
			off += 12
			total++
			if n.width == 0 || n.width > len(b)-off {
				return nil, f.ErrCorrupt
			}
			raw := bytes.TrimRight(b[off:off+n.width], "\x00")
			off += n.width
			name := string(raw)
			path, ok := dir.path.Child(name)
			if n.width-len(raw) > 3 || !ok || used[name] || d.flags&sorted != 0 && name <= prior {
				return nil, f.ErrCorrupt
			}
			pathsLeft -= path.Cost()
			if pathsLeft < 0 {
				return nil, f.ErrBudget
			}
			used[name], prior = true, name
			item := entry{inode: n, path: path, parent: dir.at}
			switch n.kind {
			case folder:
				queue = append(queue, item)
			case regular, symlink:
				if (n.size == 0) != (n.start == 0) || n.start != 0 && n.start < d.root.start {
					return nil, f.ErrCorrupt
				}
				order = append(order, item)
			case 0x1000, 0x2000, 0x6000, 0xc000: // FIFO, character/block device, socket
				if n.start != 0 {
					return nil, f.ErrCorrupt
				}
			default:
				return nil, f.ErrCorrupt
			}
		}
	}
	if total != d.files {
		return nil, f.ErrCorrupt
	}
	return order, nil
}

// CramFS stores no page size. The count is for distinct payload tables,
// including symlinks. Equal candidate counts imply identical page counts
// in every file by monotonicity, hence single-page nonempty files only.
func (d *disk) geometry(entries []entry) (int64, bool, error) {
	lengths := map[int64]int64{}
	for _, n := range entries {
		if n.size == 0 {
			continue
		}
		if size, ok := lengths[n.start]; ok && n.size != size {
			return 0, false, f.ErrCorrupt
		}
		lengths[n.start] = n.size
	}
	var result int64
	for page := int64(512); page <= 65536; page *= 2 {
		if d.size%page != 0 {
			continue
		}
		var count int64
		for _, size := range lengths {
			count += (size + page - 1) / page
		}
		if count != int64(d.blocks) {
			continue
		}
		if result != 0 {
			return result, true, nil
		}
		result = page
	}
	if result == 0 {
		return 0, false, f.ErrCorrupt
	}
	return result, false, nil
}

func id(n int64) string { return strconv.FormatInt(n, 10) }

func (d *disk) scan(ctx context.Context, s *scanner, integrity string) error {
	order, e := d.walk(ctx)
	if e != nil {
		return e
	}
	page, ambiguous, e := d.geometry(order)
	if e != nil {
		return e
	}
	geometry := fmt.Sprintf("page size %d from unique table lengths and FSID blocks", page)
	if ambiguous {
		geometry = "page size ambiguous, all nonempty files have a single page"
	}
	tables := make(map[int64][]f.Run)
	remaining := int64(maxPages)
	for _, n := range order {
		if e := ctx.Err(); e != nil {
			return e
		}
		remaining -= (n.size + page - 1) / page
		if remaining < 0 {
			return f.ErrBudget
		}
		runs, ok := tables[n.start]
		if !ok && n.size > 0 {
			runs, e = d.mapPages(ctx, n.inode, page, ambiguous)
			if e != nil {
				return e
			}
			tables[n.start] = runs
		}
		if n.kind != regular {
			continue
		}
		link := f.Named(f.Link{Parent: id(n.parent), Visibility: f.Visible, Proven: true, Reason: "bounded CramFS directory ancestry and unique component"}, n.path)
		// Two names may point at one deduplicated stream without being hard
		// links. Keep each directory entry as its own logical object.
		obj := f.Object{Key: f.Key{Volume: d.id, Object: id(n.at)}, Links: []f.Link{link}, Runs: runs, Status: f.Live, Size: n.size,
			Evidence: []f.Finding{
				{Check: "CramFS FSID v2 CRC32", Result: integrity, Reason: fmt.Sprintf("image bytes [%d,%d), checksum field zeroed, no independent authenticity proof", d.at, d.size)},
				{Check: "CramFS inode", Result: "mapped", Reason: fmt.Sprintf("record %d, table %d, %s", n.at, n.start, geometry)},
			}}
		s.files = append(s.files, obj)
	}
	hits, e := u.FindOverlaps(ctx, []f.Slot{{ID: d.m.ID, Size: d.size, Role: d.m.Role}}, d.claims)
	if e != nil {
		return e
	}
	if len(hits) > 0 {
		return f.ErrCorrupt
	}
	return nil
}
