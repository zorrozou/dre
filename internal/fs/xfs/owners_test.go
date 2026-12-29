package xfs

import (
	"context"
	"errors"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestOwnerFragments(t *testing.T) {
	const b = 4096
	ctx := t.Context()
	reset := func() (*disk, inode) {
		o := &ownerTable{occupied: []region{{0, 20}, {64, 69}}, file: []reverseExtent{{region{64, 65}, 140, 0}, {region{66, 69}, 140, 2}, {region{65, 66}, 141, 0}}, tree: []reverseExtent{{region{14, 16}, 140, treeMap}}}
		d := &disk{geometry: geometry{id: "test", block: b, sector: 512, agblocks: 128, blocks: 128, ags: 1, agbits: 7, inobits: 3, inopb: 8, inodeSize: 512, rmap: true}, m: f.Member{ID: "data", Size: 128 * b},
			groups: []ag{{owners: o, spaceOK: true, filesOK: true, extents: []region{{20, 64}, {69, 128}}}}}
		in := inode{number: 140, mode: regular, format: extents, links: 1, body: make([]byte, 16), count: 1, size: 4*b + 5}
		be.PutUint64(in.body[8:], 64<<21|5)
		return d, in
	}
	type piece struct {
		state f.State
		bytes int64
	}
	check := func(d *disk, in inode, deleted bool, want ...piece) []f.Run {
		t.Helper()
		runs, e := d.mapping(ctx, in, deleted)
		if e != nil || len(runs) != len(want) {
			t.Fatal(e, runs, want)
		}
		var n int64
		for i, r := range runs {
			if r.Offset != n || r.State != want[i].state || r.Length != want[i].bytes {
				t.Fatal(i, r, runs)
			}
			if r.State == f.Data {
				if r.Physical != 64*b+r.Offset || r.Member != "data" {
					t.Fatal(i, r)
				}
			} else if r.Physical != 0 || r.Member != "" || r.Reason == "" {
				t.Fatal(i, r)
			}
			n += r.Length
		}
		if n != in.size {
			t.Fatal(n, in.size)
		}
		return runs
	}
	d, in := reset()
	g := &d.groups[0]
	o := g.owners
	if o.cost() != 6 || !o.ownsTree(140, 14) || !o.ownsTree(140, 15) || o.ownsTree(141, 14) || o.ownsTree(140, 16) {
		t.Fatal(o)
	}
	runs := check(d, in, false, piece{f.Data, b}, piece{f.Missing, b}, piece{f.Data, 2*b + 5})
	if ev, ok := d.ownerFinding(in, false, runs); !ok || ev.Result != "corroborated" {
		t.Fatal(ev)
	}
	o.file[1].first = 67
	o.file[1].end = 70
	check(d, in, false, piece{f.Data, b}, piece{f.Missing, b}, piece{f.Missing, 2*b + 5})
	o.file[1] = reverseExtent{region{66, 69}, 140, unwrittenMap | 2}
	check(d, in, false, piece{f.Data, b}, piece{f.Missing, b}, piece{f.Missing, 2*b + 5})
	in.body[0] = 128
	check(d, in, false, piece{f.Missing, b}, piece{f.Missing, b}, piece{f.Zero, 2*b + 5})
	in.body[0] = 0
	g.extents = []region{{20, 128}}
	o.occupied = []region{{0, 20}, {65, 66}, {68, 75}}
	runs = check(d, in, true, piece{f.Data, b}, piece{f.Missing, b}, piece{f.Data, 2 * b}, piece{f.Missing, 5})
	if ev, ok := d.ownerFinding(in, true, runs); !ok || ev.Result != "corroborated" {
		t.Fatal(ev)
	}
	g.owners = nil
	g.mapUnknown = true
	check(d, in, true, piece{f.Missing, in.size})
	if _, e := g.unused(65); !errors.Is(e, f.ErrGap) {
		t.Fatal(e)
	}
	g.extents = nil
	runs = check(d, in, false, piece{f.Data, in.size})
	if ev, ok := d.ownerFinding(in, false, runs); !ok || ev.Result != "incomplete" {
		t.Fatal(ev)
	}
	if ev, ok := d.ownerFinding(in, false, nil); ok {
		t.Fatal(ev)
	}
	d.rmap = false
	if _, ok := d.ownerFinding(in, false, runs); ok {
		t.Fatal("invented ownership")
	}
	d, in = reset()
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, e := d.mapping(cancelled, in, false); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}

func TestReverseDirectoryRequiresOwner(t *testing.T) {
	// Stop before any data I/O if even the last block of the
	// directory record lacks the matching claim.
	d := &disk{geometry: geometry{block: 1024, dirBlock: 4096, rmap: true, agblocks: 128, ags: 1, agbits: 7, blocks: 128}, groups: []ag{{spaceOK: true, owners: &ownerTable{file: []reverseExtent{{region{32, 35}, 50, 0}}}}}}
	in := inode{number: 50, size: 4096, format: extents, mode: directory, count: 1, body: make([]byte, 16)}
	be.PutUint64(in.body[8:], 32<<21|4)
	if _, e := d.dirEntries(t.Context(), in, 40); !errors.Is(e, f.ErrGap) {
		t.Fatal(e)
	}
}
