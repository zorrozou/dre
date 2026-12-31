package xfs

import (
	"context"
	"errors"
	"math"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestV4CatalogWidths(t *testing.T) {
	for _, c := range []struct {
		n    int64
		a, i uint
		ok   bool
	}{
		{1, 28, 4, true}, {2, 28, 4, false}, {8192, 15, 4, true}, {8193, 15, 4, false},
		{0, 10, 4, false}, {3, 61, 4, false}, {math.MaxInt64, 8, 2, false},
	} {
		if (geometry{ags: c.n, agbits: c.a, inobits: c.i}).shortV4IDs() != c.ok {
			t.Fatal(c)
		}
	}
}

func TestV4CatalogMerged(t *testing.T) {
	ctx := context.Background()
	raw := make([]byte, 512)
	p := f.DirectoryPage{Span: f.Span{Offset: 8192, Length: 512}}
	d := &disk{
		geometry: geometry{v4: true, dirBlock: 512, agbits: 12, ags: 1, inobits: 2, ftype: true},
		groups:   []ag{{filesOK: true, inodes: []chunk{{first: 128, free: math.MaxUint64}}}},
	}
	report := new(f.DirectoryReport)
	v := v4Catalog{d: d, report: report}
	page := v4Directory{unused: []region{{48, 96}}, leaves: map[uint32]int{}, stale: map[uint32]bool{}}
	for i, label := range []string{"previous", "past-two"} {
		m := raw[48+24*i:]
		be.PutUint64(m, 132+uint64(i))
		m[8] = 8
		copy(m[9:], label)
		m[17] = 1
		be.PutUint16(m[22:], 48)
		page.leaves[directoryHash(label)] = 1
		page.stale[directoryHash(label)] = true
	}
	be.PutUint16(raw[48:], 0xffff)
	be.PutUint16(raw[50:], 48)
	check := func(want ...string) {
		t.Helper()
		r, e := v.slack(ctx, p, page, raw)
		if e != nil || len(r) != len(want) {
			t.Fatal(r, e, want)
		}
		for i, row := range r {
			if row.Object != want[i] || row.Slot == nil || row.Slot.Unused == nil || row.Slot.Unused.Offset != 8240 ||
				row.Target != "deleted" || row.Evidence != "slack" || row.Kind != "file" {
				t.Fatal(row)
			}
		}
	}
	check("132", "133")
	d.agbits = 30
	d.ags = 2
	d.groups = append(d.groups, ag{})
	check("133")
	d.agbits = 12
	d.ags = 1
	page.rows = []entry{{number: 133}}
	check("132")
	page.rows = nil
	h := directoryHash("previous")
	page.leaves[h] = 2
	check("133")
	page.leaves[h] = 1
	delete(page.stale, h)
	check("133")
	page.stale[h] = true
	d.groups[0].inodes[0].free &^= 1 << 4
	check("133")
	d.groups[0].inodes[0].holes = 2
	check()
	d.groups[0].inodes[0].holes = 0
	d.groups[0].inodes[0].free = math.MaxUint64
	raw[56] = 0
	check()
	raw[56] = 8
	page.unused[0].end = 520
	if _, e := v.slack(ctx, p, page, raw); !errors.Is(e, f.ErrCorrupt) {
		t.Fatal(e)
	}
	page.unused[0].end = 96
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, e := v.slack(canceled, p, page, raw); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	check("132", "133")
}
