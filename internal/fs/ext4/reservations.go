package ext4

import (
	"context"
	"fmt"
	"slices"
	"sort"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// The main and backup superblocks describe the same set of reserved
// groups. Keep a constant-size rule on ordinary probes. Recovery methods
// that require corroboration keep their own separate evidence.
type superPlacement struct {
	sparse, two   bool
	first, second int64
	extra         int64
}

func placement(b []byte) superPlacement {
	p := superPlacement{sparse: u32(b, 100)&1 != 0, two: u32(b, 92)&0x200 != 0}
	if p.two {
		p.first, p.second = int64(u32(b, 0x24c)), int64(u32(b, 0x250))
	}
	if u32(b, 92)&0x10 != 0 {
		p.extra = int64(u16(b, 206))
	}
	return p
}

func (p superPlacement) contains(i int64) bool {
	if i <= 0 {
		return i == 0
	}
	if p.two {
		return i == p.first || i == p.second
	}
	if !p.sparse || i == 1 {
		return true
	}
	for _, n := range []int64{3, 5, 7} {
		x := i
		for x%n == 0 {
			x /= n
		}
		if x == 1 {
			return true
		}
	}
	return false
}

// System storage is accounted for in filesystem blocks, without one
// allocation per journal block. Owner zero represents a disputed range.
type systemRange struct {
	first, end int64
	owner      uint32
}

func (d *disk) systemInode(n uint32) bool {
	return int64(n) < d.firstInode && n != 2 || slices.Contains(d.reserved, n)
}

func (d *disk) reserveSystems(ctx context.Context) ([]f.Finding, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var areas []systemRange
	var issues []f.Finding
	// Reserved descriptor space and backup headers are protected
	// separately. The resize inode carries an additional index block.
	numbers := slices.Clone(d.reserved)
	if d.placement.extra > 0 {
		numbers = append(numbers, 7)
	}
	for i, id := range numbers {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if slices.Contains(numbers[:i], id) {
			continue
		}
		err := d.collectSystem(ctx, id, func(start, count int64) error {
			if start <= 0 || count <= 0 || start > d.blocks-count {
				return f.ErrCorrupt
			}
			if len(areas) > 0 {
				r := &areas[len(areas)-1]
				if r.owner == id && start == r.end {
					r.end += count
					return nil
				}
			}
			if len(areas) >= 1<<18 {
				return f.ErrBudget
			}
			areas = append(areas, systemRange{start, start + count, id})
			return nil
		})
		if err != nil {
			if !isolated(err) {
				return nil, err
			}
			issues = append(issues, f.Finding{Check: "ext4 system allocation", Result: "incomplete", Reason: fmt.Sprintf("could not account for all storage of system inode %d", id)})
		}
	}
	sort.Slice(areas, func(i, j int) bool { return areas[i].first < areas[j].first })
	ambiguous := false
	out := areas[:0]
	for _, r := range areas {
		if len(out) > 0 && out[len(out)-1].end > r.first {
			prev := &out[len(out)-1]
			prev.end = max(prev.end, r.end)
			if prev.owner != r.owner {
				ambiguous = true
				prev.owner = 0
			}
			continue
		}
		out = append(out, r)
	}
	if ambiguous {
		issues = append(issues, f.Finding{Check: "ext4 system allocation", Result: "conflict", Reason: "system inodes claim overlapping blocks"})
	}
	d.system = out
	return issues, nil
}

func (d *disk) collectSystem(ctx context.Context, id uint32, watch func(int64, int64) error) error {
	n := int64(id)
	if n < 1 || n > d.inodes {
		return f.ErrCorrupt
	}
	active, err := d.allocation(ctx, (n-1)/d.ipg, (n-1)%d.ipg, true)
	if err != nil {
		return err
	}
	if !active {
		return f.ErrCorrupt
	}
	in, err := d.inodeAt(ctx, n)
	if err != nil {
		return err
	}
	if in.kind != modeFile || in.links == 0 || in.dtime != 0 {
		return f.ErrCorrupt
	}
	if id == 7 && d.placement.extra > 0 {
		// The indirect blocks below this root are themselves reserved
		// descriptor slots. Do not descend into those slots as file data.
		if in.flags&(inlineFlag|extentFlag) != 0 {
			return f.ErrCorrupt
		}
		return watch(int64(u32(in.bytes, 40+13*4)), 1)
	}
	if in.flags&inlineFlag != 0 {
		return nil
	}
	runs, err := d.walkMapping(ctx, in, watch, nil)
	if err != nil {
		return err
	}
	for _, r := range runs {
		if r.State == f.Missing || r.State == f.Unreadable {
			return f.ErrGap
		}
	}
	return nil
}

func (d *disk) metadataBlock(b int64) bool { return d.reservedFor(b, 0) }

func (d *disk) reservedFor(b int64, owner uint32) bool {
	if d.fixedBlock(b) {
		return true
	}
	if loc, ok := d.directoryBlocks[uint64(b)]; ok && (owner == 0 || loc.dir.num != owner) {
		return true
	}
	i := sort.Search(len(d.system), func(i int) bool { return d.system[i].end > b })
	return i < len(d.system) && d.system[i].first <= b && (owner == 0 || d.system[i].owner != owner)
}

func (m *mapper) reserved(no int64) bool {
	var owner uint32
	// Internal readers may follow their own current mapping. A historical
	// claim, deleted object or ordinary file never inherits this exception.
	if m.prior == nil && !m.in.deleted && m.in.links > 0 && (m.in.kind == modeDir || m.d.systemInode(m.in.num)) {
		owner = m.in.num
	}
	return m.d.reservedFor(no, owner)
}

// Index pages belong to an individual inode version. A pointer may be
// discovered after a lower logical range has already been mapped. Check the
// finished runs, independent of traversal order, without reading payload.
func (m *mapper) finishRuns() ([]f.Run, error) {
	if len(m.indexBlocks) == 0 {
		return m.runs, nil
	}
	slices.Sort(m.indexBlocks)
	out := mapper{d: m.d, in: m.in}
	for _, r := range m.runs {
		if err := m.ctx.Err(); err != nil {
			return nil, err
		}
		if r.State == f.Data {
			end := r.Physical + r.Length
			start := sort.Search(len(m.indexBlocks), func(i int) bool { return m.indexBlocks[i]+m.d.block > r.Physical })
			for _, at := range m.indexBlocks[start:] {
				if at >= end {
					break
				}
				lo := r.Offset + (max(at, r.Physical) - r.Physical)
				hi := r.Offset + (min(at+m.d.block, end) - r.Physical)
				if err := out.push(lo, r.Physical+(out.cursor-r.Offset), r.State, r.Reason); err != nil {
					return nil, err
				}
				if err := out.push(hi, 0, f.Missing, "file mapping index block"); err != nil {
					return nil, err
				}
			}
		}
		if err := out.push(r.End(), r.Physical+(out.cursor-r.Offset), r.State, r.Reason); err != nil {
			return nil, err
		}
	}
	return out.runs, nil
}
