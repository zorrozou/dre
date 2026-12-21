package fat

import (
	"context"
	"errors"
	"fmt"
	"github.com/zorrozou/dre/pkg/names"

	c "github.com/zorrozou/dre/pkg/cluster"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func expandCase(raw []byte) ([]uint16, error) {
	if len(raw) == 0 || len(raw) > 131072 || len(raw)%2 != 0 {
		return nil, f.ErrCorrupt
	}
	table := make([]uint16, 0, 65536)
	for i := 0; i < len(raw); i += 2 {
		if len(table) == 65536 {
			return nil, f.ErrCorrupt
		}
		k := u16(raw, i)
		if len(raw) != 131072 && k == 0xffff && len(table) != 65535 {
			if i+4 > len(raw) {
				return nil, f.ErrCorrupt
			}
			n := int(u16(raw, i+2))
			i += 2
			if n == 0 || n > 65536-len(table) {
				return nil, f.ErrCorrupt
			}
			for ; n > 0; n-- {
				table = append(table, uint16(len(table)))
			}
		} else {
			table = append(table, k)
		}
	}
	if len(table) != 65536 {
		return nil, f.ErrCorrupt
	}
	for i := 0; i < 128; i++ {
		want := uint16(i)
		if i >= 'a' && i <= 'z' {
			want -= 32
		}
		if table[i] != want {
			return nil, f.ErrCorrupt
		}
	}
	return table, nil
}

// Open the system file by its FAT chain before using the allocation bitmap.
// After bootstrap, also require every metadata cluster to be marked in use.
func (s *scanner) systemFile(ctx context.Context, entry slot, limit int64) (f.View, *file, error) {
	b := entry.b
	length := int64(u64(b, 24))
	first := uint64(u32(b, 20))
	if length <= 0 || length > limit {
		return nil, nil, f.ErrCorrupt
	}
	n := &file{at: entry.at, first: first, size: length, initialized: length}
	if err := s.live(ctx, n); err != nil {
		return nil, nil, err
	}
	if n.skipped || n.stop.Status != c.End || n.conflicting || int64(len(n.ids)) != (length-1)/s.grid.Unit+1 {
		return nil, nil, f.ErrCorrupt
	}
	var parts []c.Segment
	for _, id := range n.ids {
		parts = segment(parts, id, f.Data, "")
	}
	runs, e := s.grid.Map(s.member.ID, length, length, parts)
	if e != nil {
		return nil, nil, e
	}
	vol, e := f.NewVolume("system", s.member.Version, []f.Member{s.member})
	if e != nil {
		return nil, nil, e
	}
	view, e := vol.Map(fmt.Sprintf("metadata-%d", entry.at), length, runs)
	return view, n, e
}

func (s *scanner) bootstrap(ctx context.Context, root *file, slots []slot) error {
	ex := s.ex
	var maps [2]*slot
	var cases *slot
	for i := range slots {
		x := &slots[i]
		switch x.b[0] {
		case 0x81:
			which := int(x.b[1])
			if which >= ex.count || maps[which] != nil {
				return f.ErrCorrupt
			}
			maps[which] = x
		case 0x82:
			if cases != nil {
				return f.ErrCorrupt
			}
			cases = x
		}
	}
	if cases == nil || maps[ex.active] == nil || (ex.count == 2 && maps[1-ex.active] == nil) {
		return f.ErrCorrupt
	}
	bitmapSize := int64((s.grid.Count() + 7) / 8)
	if int64(u64(maps[ex.active].b, 24)) != bitmapSize {
		return f.ErrCorrupt
	}
	bitmap, a, err := s.systemFile(ctx, *maps[ex.active], bitmapSize)
	if err != nil {
		return err
	}
	up, b, err := s.systemFile(ctx, *cases, 131072)
	if err != nil {
		return err
	}
	system := []*file{root, a, b}
	if ex.count == 2 {
		// Protect the other bitmap's physical allocation from file claims.
		// Only the active FAT can locate it. Never use its stale bits.
		other := maps[1-ex.active]
		if int64(u64(other.b, 24)) != bitmapSize {
			return f.ErrCorrupt
		}
		_, stale, e := s.systemFile(ctx, *other, bitmapSize)
		if e != nil {
			return e
		}
		system = append(system, stale)
	}
	ex.bitmap, err = c.NewTable(bitmap, f.Span{Length: bitmapSize}, 1, c.LSB0)
	if err != nil {
		return err
	}
	for _, item := range system {
		if item.conflicting {
			return f.ErrCorrupt
		}
		for _, id := range item.ids {
			claim, e := ex.bitmap.At(ctx, id-2)
			if e != nil {
				return e
			}
			if claim != 1 {
				return f.ErrCorrupt
			}
		}
	}
	raw, ok, err := f.Exact(ctx, up, 0, b.size)
	if err != nil {
		return err
	}
	if !ok || exSum(raw, false) != u32(cases.b, 4) {
		s.note(cases.at, "up-case table missing or checksum invalid, names unproven")
		return nil
	}
	ex.upcase, err = expandCase(raw)
	if err != nil {
		s.note(cases.at, "invalid up-case table, names unproven")
		return nil
	}
	weights := make([]uint32, len(ex.upcase))
	for i, k := range ex.upcase {
		weights[i] = uint32(k)
	}
	ex.order, ok = names.NewOrder(names.UTF16LE, weights)
	if !ok {
		return f.ErrCorrupt
	}
	return nil
}

func (s *scanner) exAvailable(ctx context.Context, id uint64, deleted bool) (bool, error) {
	if id < 2 || id-2 >= s.grid.Count() || s.ex.bitmap == nil {
		return false, f.ErrCorrupt
	}
	bit, err := s.ex.bitmap.At(ctx, id-2)
	if errors.Is(err, f.ErrGap) {
		return false, nil
	}
	return (bit == 0) == deleted, err
}
