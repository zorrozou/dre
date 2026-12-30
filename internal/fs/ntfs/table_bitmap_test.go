package ntfs

import (
	"context"
	"errors"
	"slices"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func bitmapLinkSeed() (map[uint16]attribute, []listEntry) {
	base := map[uint16]attribute{
		1: {kind: 0x10}, 2: {kind: filename}, 3: {kind: dataAttr}, 4: {kind: attrList},
	}
	entries := []listEntry{
		{kind: 0x10, instance: 1, segment: ref{0, 1}},
		{kind: filename, instance: 2, segment: ref{0, 1}},
		{kind: dataAttr, instance: 3, segment: ref{0, 1}},
	}
	return base, entries
}

func TestTableLinkBudget(t *testing.T) {
	base, entries := bitmapLinkSeed()
	for i := 0; i < maxTableExtensions; i++ {
		e := listEntry{kind: dataAttr, segment: ref{uint64(i + 16), 3}, start: uint64(i + 1)}
		if i >= maxTableExtensions-2 {
			e.kind = bitmapAttr
			e.start = uint64(i - (maxTableExtensions - 2))
		}
		entries = append(entries, e)
	}
	got, err := matchTableLinks(1, base, entries)
	if err != nil || len(got.data) != maxTableExtensions-2 || len(got.bitmap) != 2 || len(got.slots) != maxTableExtensions {
		t.Fatalf("links %d, %d, %d: %v", len(got.data), len(got.bitmap), len(got.slots), err)
	}
	more := listEntry{kind: bitmapAttr, segment: ref{300, 3}, start: 2}
	if _, err := matchTableLinks(1, base, append(entries, more)); !errors.Is(err, f.ErrCorrupt) {
		t.Fatal(err)
	}
	for _, edit := range []func([]listEntry){
		func(x []listEntry) { x[0] = x[1] },
		func(x []listEntry) { x[1].segment.seq++ },
		func(x []listEntry) { x[2].instance = 4 },
		func(x []listEntry) { x[2], x[3] = x[3], x[2] },
		func(x []listEntry) { x[3].segment.index = 1 << 24 },
		func(x []listEntry) { x[3].start = 0 },
		func(x []listEntry) { x[3].name = "unrelated" },
		func(x []listEntry) { x[len(x)-1].segment = x[3].segment },
		func(x []listEntry) { x[len(x)-1].segment.seq = 0 },
		func(x []listEntry) { x[len(x)-1].segment.index = 15 },
	} {
		altered := slices.Clone(entries)
		edit(altered)
		if _, err := matchTableLinks(1, base, altered); !errors.Is(err, f.ErrCorrupt) {
			t.Fatal(err)
		}
	}
}

func TestTableBitmapIsolation(t *testing.T) {
	const c = 512
	run := func(vcn, lcn int64) f.Run {
		return f.Run{Span: f.Span{Offset: vcn * c, Length: c}, Physical: lcn * c, State: f.Data, Member: "disk"}
	}
	bt := attribute{kind: bitmapAttr, size: c + 8, joined: []f.Run{run(0, 48), run(1, 27)}}
	chain := &tableChain{root: record{attrs: []attribute{{kind: dataAttr, joined: []f.Run{run(0, 4)}}, bt}}, bitmapLinks: 2}
	d := &disk{geometry: geometry{cluster: c, recordSize: 1024, mft: 4 * c, mirror: 60 * c, limit: 80 * c}, chain: chain}
	if err := d.reserveSystem(t.Context()); err != nil {
		t.Fatal(err)
	}
	d.system.normalize()
	for _, n := range []int64{48, 27} {
		if d.system.contains(n*c-1) || d.system.contains((n+1)*c) {
			t.Fatal("reserved adjacent data")
		}
		for _, offset := range []int64{0, 7, 8, 511} {
			for _, kind := range []uint32{dataAttr, attrList} {
				for _, file := range []record{{flags: 1}, {}} {
					reason, err := d.clusterIssue(t.Context(), file, kind, n*c+offset)
					if err != nil || reason != metadataConflict {
						t.Fatal(n, offset, kind, reason, err)
					}
				}
			}
		}
	}
	chain.root.attrs[1].joined = nil
	if err := d.reserveSystem(t.Context()); !errors.Is(err, f.ErrCorrupt) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := d.joinTableBitmap(ctx, chain, tableLinks{}, nil, 4160); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func FuzzTableLinks(t *testing.F) {
	t.Add([]byte{0, 16, 1, 0, 1, 58, 0, 0})
	t.Add([]byte{1, 58, 0, 0})
	t.Add([]byte{0, 24, 1, 0, 1, 24, 0, 1})
	t.Fuzz(func(t *testing.T, b []byte) {
		if len(b) > 4*(maxTableExtensions+2) {
			return
		}
		base, entries := bitmapLinkSeed()
		for ; len(b) >= 4; b = b[4:] {
			kind := []uint32{dataAttr, bitmapAttr, filename, attrList}[b[0]%4]
			e := listEntry{kind: kind, instance: uint16(b[3]), segment: ref{uint64(b[1]), 1}, start: uint64(b[2])}
			entries = append(entries, e)
		}
		links, err := matchTableLinks(1, base, entries)
		if err != nil {
			return
		}
		if len(links.slots) == 0 || len(links.slots) > maxTableExtensions || len(links.data)+len(links.bitmap) != len(links.slots)+len(links.pairs) ||
			len(links.data)+len(links.bitmap) > maxTableExtensions ||
			len(entries) != len(links.slots)+len(links.pairs)+3 {
			t.Fatal(links)
		}
		seen := map[int64]bool{}
		for _, n := range links.slots {
			if n < 16 || seen[n] {
				t.Fatal(links.slots)
			}
			seen[n] = true
		}
		for n, p := range links.pairs {
			if !seen[int64(n)] || n != p.data.segment.index || p.data.segment != p.bitmap.segment || p.data.instance == p.bitmap.instance || p.data.kind != dataAttr || p.bitmap.kind != bitmapAttr || !slices.Contains(links.data, p.data) || !slices.Contains(links.bitmap, p.bitmap) || p.saved.kind != 0 {
				t.Fatal(n, p)
			}
		}
		for _, e := range links.data {
			if e.kind != dataAttr || e.start == 0 {
				t.Fatal(e)
			}
		}
		for _, e := range links.bitmap {
			if e.kind != bitmapAttr {
				t.Fatal(e)
			}
		}
	})
}
