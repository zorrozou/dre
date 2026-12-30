package ntfs

import (
	"context"
	"errors"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestLinkedTableReservations(t *testing.T) {
	const cluster = 4096
	piece := func(vcn, lcn, n int64) f.Run {
		return f.Run{Span: f.Span{Offset: vcn * cluster, Length: n * cluster}, Physical: lcn * cluster, State: f.Data, Member: "disk"}
	}
	full := []f.Run{piece(0, 4, 8), piece(8, 72, 10)}
	visible := append([]f.Run(nil), full...)
	visible[1].Length = 8*cluster + 17
	// Neither the initialized table view nor the first record alone
	// covers the allocation tail in the second segment.
	d := &disk{geometry: geometry{cluster: cluster, limit: 128 * cluster, mft: 4 * cluster, mirror: 56 * cluster, recordSize: 1024},
		mftRuns: visible, chain: &tableChain{root: record{attrs: []attribute{{kind: dataAttr, joined: full}}}}}
	if e := d.reserveSystem(t.Context()); e != nil {
		t.Fatal(e)
	}
	d.system.normalize()
	if d.system.contains(71*cluster) || d.system.contains(82*cluster) {
		t.Fatal(d.system)
	}
	for n := int64(72); n < 82; n++ {
		for _, file := range []record{{flags: 1}, {}} {
			issue, e := d.clusterIssue(t.Context(), file, dataAttr, n*cluster)
			if e != nil || issue != metadataConflict {
				t.Fatal(n, file.flags, issue, e)
			}
		}
	}
	if d.mftRuns[1].End() != 16*cluster+17 {
		t.Fatal("allocation became logical content")
	}
	d.chain.root.attrs = nil
	if e := d.reserveSystem(t.Context()); !errors.Is(e, f.ErrCorrupt) {
		t.Fatal(e)
	}
}

func TestLinkedTablePrefix(t *testing.T) {
	d := disk{geometry: geometry{cluster: 4096, recordSize: 1024}}
	base := record{seq: 1}
	valid := listEntry{kind: dataAttr, segment: ref{16, 3}, start: 4}
	// A reference to the first byte after the mapped prefix cannot be
	// resolved by guessing where the next disk extent might start.
	parts := []f.Run{{Span: f.Span{Length: 16 * 1024}, State: f.Data}}
	for _, x := range []listEntry{valid, {kind: dataAttr, segment: ref{15, 3}, start: 4},
		{kind: dataAttr, segment: ref{16, 0}, start: 4}, {kind: dataAttr, segment: ref{1<<48 - 1, 2}, start: 4}} {
		if _, e := d.tableExtension(t.Context(), base, x, parts, 64, nil); !errors.Is(e, f.ErrCorrupt) {
			t.Fatal(x, e)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := d.linkedMFT(ctx, base); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}

// Unlike a user's own nonresident list, an external MFT list belongs
// exclusively to the system, including the unused part of its cluster.
func TestLinkedTableListReservations(t *testing.T) {
	const c = 4096
	span := func(physical int64) f.Run {
		return f.Run{Span: f.Span{Length: c}, Physical: physical * c, State: f.Data, Member: "disk"}
	}
	d := &disk{geometry: geometry{cluster: c, limit: 64 * c, mft: 4 * c, mirror: 48 * c, recordSize: 1024},
		chain: &tableChain{root: record{attrs: []attribute{{kind: dataAttr, joined: []f.Run{span(4)}}}}, listRuns: []f.Run{span(29)}}}
	if e := d.reserveSystem(t.Context()); e != nil {
		t.Fatal(e)
	}
	d.system.normalize()
	if d.system.contains(29*c-1) || d.system.contains(30*c) {
		t.Fatal(d.system)
	}
	for _, o := range []int64{29 * c, 29*c + 192, 30*c - 1} {
		for _, kind := range []uint32{dataAttr, attrList} {
			for _, r := range []record{{flags: 1}, {}} {
				issue, e := d.clusterIssue(t.Context(), r, kind, o)
				if e != nil || issue != metadataConflict {
					t.Fatal(kind, o, issue, e)
				}
			}
		}
	}
	d.chain.listRuns = []f.Run{span(64)}
	if e := d.reserveSystem(t.Context()); !errors.Is(e, f.ErrRange) {
		t.Fatal(e)
	}
}
