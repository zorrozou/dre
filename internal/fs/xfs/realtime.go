package xfs

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"math/bits"
	"slices"
	"sort"

	"github.com/zorrozou/dre/pkg/cluster"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// This is the classic, single RT address space. Incompatible superblock
// features (including metadata directories and RT groups) are checked first.
type rtGeometry struct {
	rtBlocks, rtUnit, rtCount, rtFree, rtMapBlocks int64
}

func (g *geometry) parseRT(sb []byte) bool {
	g.rtBlocks = int64(u64(sb, 16))
	g.rtCount = int64(u64(sb, 24))
	g.rtUnit = int64(u32(sb, 80))
	g.rtMapBlocks = int64(u32(sb, 92))
	g.rtFree = int64(u64(sb, 152))
	if g.rtBlocks == 0 {
		return g.rtCount == 0 && g.rtMapBlocks == 0 && g.rtFree == 0 && sb[125] == 0
	}
	if g.rtBlocks < 0 || g.rtBlocks > math.MaxInt64/g.block || g.rtCount < 1 || g.rtFree < 0 || g.rtFree > g.rtCount ||
		g.rtUnit*g.block < 4096 || g.rtUnit*g.block > 1<<30 || g.rtCount != g.rtBlocks/g.rtUnit ||
		g.rtMapBlocks != (g.rtCount-1)/(8*g.block)+1 || int(sb[125]) != bits.Len64(uint64(g.rtCount))-1 ||
		g.rbm == 0 || g.rsum == 0 || g.rbm == g.rsum || g.rbm == g.root || g.rsum == g.root {
		return false
	}
	_, e := g.inodeOffset(g.rbm)
	_, e2 := g.inodeOffset(g.rsum)
	return e == nil && e2 == nil
}

func rtMember(v f.Volume) (f.Member, bool) {
	for _, m := range v.Members() {
		if m.Role == rtRole {
			return m, true
		}
	}
	return f.Member{}, false
}

func (d *disk) matchRT() (f.Member, error) {
	m, ok := rtMember(d.vol)
	if !ok || m.View == nil {
		return f.Member{}, fmt.Errorf("%w: XFS realtime member unavailable", f.ErrGap)
	}
	if d.rtBlocks == 0 || m.Size != d.rtBlocks*d.block {
		return f.Member{}, fmt.Errorf("%w: XFS realtime member %s size mismatch", f.ErrRange, m.ID)
	}
	return m, nil
}

// These internal files live on the primary member. Zero-fill, an unwritten
// extent or a partial allocation map cannot establish a free RT block.
func (d *disk) rtMetadata(ctx context.Context, no uint64, size int64, occupied *[]f.Span) ([]byte, error) {
	if size <= 0 || size > 16<<20 {
		return nil, f.ErrBudget
	}
	if !d.allocated(no) {
		return nil, f.ErrCorrupt
	}
	in, e := d.inodeAt(ctx, no)
	if e != nil {
		return nil, e
	}
	if in.realtime || in.mode != regular || in.links != 1 || in.size != size || in.count == 0 {
		return nil, f.ErrCorrupt
	}
	runs, e := d.mapping(ctx, in, false)
	if e != nil {
		return nil, e
	}
	for _, r := range runs {
		if r.State != f.Data || r.Member != d.m.ID {
			return nil, f.ErrGap
		}
		*occupied = append(*occupied, f.Span{Offset: r.Physical, Length: r.Length})
	}
	view, e := d.vol.MapObject("xfs-rt-metadata", f.Object{Runs: runs, Status: f.Live, Size: size})
	if e != nil {
		return nil, e
	}
	b, ok, e := f.Exact(ctx, view, 0, size)
	if e != nil {
		return nil, e
	}
	if !ok {
		return nil, f.ErrGap
	}
	return b, nil
}

// The old RT bitmap and its two-dimensional free-space summary store
// native 32-bit words. A run increments the cell selected by floor(log2(
// run length in RT extents)) and the bitmap block containing its first bit.
func (g geometry) rtDecode(ctx context.Context, bitmap, summary []byte, big bool) ([]region, error) {
	levels := int64(bits.Len64(uint64(g.rtCount)))
	cells := levels * g.rtMapBlocks
	if g.rtCount <= 0 || g.rtMapBlocks <= 0 || g.block <= 0 || g.rtUnit <= 0 || cells <= 0 || cells > 1<<22 || cells > int64(len(summary))/4 {
		return nil, f.ErrCorrupt
	}
	counts := make([]uint32, cells)
	var free int64
	var spans []region
	m := cluster.Bitmap{WordBytes: 4, BigEndian: big, Order: cluster.LSB0}
	e := m.Walk(ctx, bitmap, g.rtCount, 1<<21, func(first, n int64, set bool) error {
		if !set {
			return nil
		}
		index := int64(bits.Len64(uint64(n))-1)*g.rtMapBlocks + first/(8*g.block)
		if index >= cells || index < 0 {
			return f.ErrCorrupt
		}
		counts[index]++
		free += n
		spans = append(spans, region{first * g.rtUnit, (first + n) * g.rtUnit})
		return nil
	})
	if e != nil {
		return nil, e
	}
	if free != g.rtFree {
		return nil, f.ErrCorrupt
	}
	var order binary.ByteOrder = binary.LittleEndian
	if big {
		order = binary.BigEndian
	}
	for i, count := range counts {
		if i%4096 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		if order.Uint32(summary[i*4:]) != count {
			return nil, f.ErrCorrupt
		}
	}
	return spans, nil
}

func (g geometry) rtChoose(ctx context.Context, bitmap, summary []byte) ([]region, string, error) {
	little, el := g.rtDecode(ctx, bitmap, summary, false)
	if el != nil && !errors.Is(el, f.ErrCorrupt) {
		return nil, "", el
	}
	big, eb := g.rtDecode(ctx, bitmap, summary, true)
	if eb != nil && !errors.Is(eb, f.ErrCorrupt) {
		return nil, "", eb
	}
	switch {
	case el == nil && eb == nil:
		if !slices.Equal(little, big) {
			return nil, "", fmt.Errorf("%w: ambiguous XFS realtime word order", f.ErrCorrupt)
		}
		return little, "both orders identical", nil
	case el == nil:
		return little, "little endian", nil
	case eb == nil:
		return big, "big endian", nil
	default:
		return nil, "", fmt.Errorf("%w: XFS realtime bitmap, counters and summary disagree", f.ErrCorrupt)
	}
}

func (d *disk) openRT(ctx context.Context) error {
	m, e := d.matchRT()
	if e != nil {
		return e
	}
	var pages []f.Span
	bm, e := d.rtMetadata(ctx, d.rbm, d.rtMapBlocks*d.block, &pages)
	if e != nil {
		return fmt.Errorf("XFS realtime bitmap: %w", e)
	}
	size := int64(bits.Len64(uint64(d.rtCount))) * d.rtMapBlocks * 4
	sum, e := d.rtMetadata(ctx, d.rsum, (1+(size-1)/d.block)*d.block, &pages)
	if e != nil {
		return fmt.Errorf("XFS realtime summary: %w", e)
	}
	sort.Slice(pages, func(i, j int) bool { return pages[i].Offset < pages[j].Offset })
	for i := 1; i < len(pages); i++ {
		if pages[i].Offset < pages[i-1].End() {
			return fmt.Errorf("%w: overlapping XFS realtime indexes", f.ErrCorrupt)
		}
	}
	spans, order, e := d.rtChoose(ctx, bm, sum)
	if e != nil {
		return e
	}
	d.rt = m
	d.rtOrder = order
	d.rtSpace = ag{extents: spans, spaceOK: true}
	return nil
}

// One RT allocation can contain several adjacent written and unwritten
// records. Boundaries inside an allocation must stay contiguous in both
// address spaces. Classic RT has no shared data extents.
func (g geometry) wholeRT(spans []extent) bool {
	if g.rtUnit <= 0 {
		return false
	}
	ranges := make([]region, len(spans))
	for i, r := range spans {
		ranges[i] = region{r.physical, r.physical + r.length}
		if r.physical%g.rtUnit != 0 {
			if i == 0 || spans[i-1].logical+spans[i-1].length != r.logical || ranges[i-1].end != r.physical {
				return false
			}
		}
		if ranges[i].end%g.rtUnit != 0 && (i+1 == len(spans) || spans[i+1].physical != ranges[i].end) {
			return false
		}
	}
	sort.Slice(ranges, func(i, j int) bool { return ranges[i].first < ranges[j].first })
	for i := 1; i < len(ranges); i++ {
		if ranges[i].first < ranges[i-1].end {
			return false
		}
	}
	return true
}
