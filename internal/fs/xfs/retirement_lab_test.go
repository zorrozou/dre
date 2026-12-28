package xfs

import (
	"bytes"
	"context"
	"os"
	"strconv"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Vary the timing of committed inode snapshots in memory. The volume,
// allocation map, terminal slot and expected payload come from the kernel
// fixture. Check the drive's iterator, provenance and actual mapped bytes.
func TestLabRTTransitions(t *testing.T) {
	path := os.Getenv("DRE_RT_RELEASE")
	if path == "" || os.Getenv("DRE_REMOTE_LAB") != "1" {
		t.Skip("optional paired realtime images")
	}
	d := lab(t)
	fd, e := os.Open(path)
	if e != nil {
		t.Fatal(e)
	}
	defer fd.Close()
	info, e := fd.Stat()
	if e != nil || !info.Mode().IsRegular() {
		t.Fatal(e)
	}
	vv, e := f.ReaderView("rt", "1", fd, info.Size(), nil)
	if e != nil {
		t.Fatal(e)
	}
	vol, e := f.NewVolume("pair", "1", []f.Member{d.m, {ID: "fast", Role: rtRole, Version: "1", Size: info.Size(), View: vv}})
	if e != nil {
		t.Fatal(e)
	}
	ctx := context.Background()
	cfg := Driver{}
	p, e := cfg.Probe(ctx, vol)
	if e != nil || !p.Matched || p.Unsupported != "" {
		t.Fatal(p, e)
	}
	it, e := cfg.Open(ctx, vol, p)
	if e != nil {
		t.Fatal(e)
	}
	s := it.(*scanner)
	var old, final inode
	for _, history := range s.hist {
		for _, v := range history {
			if v.realtime && v.size == 71047 && v.links > 0 {
				old = v
				final = history[0]
				break
			}
		}
	}
	if old.lsn == 0 || final.lsn < old.lsn+4 || final.mode != 0 {
		t.Fatal(old.number, old.lsn, final.lsn)
	}
	xs, e := s.d.fork(ctx, old)
	if e != nil || len(xs) != 2 || xs[0].length != 18 || xs[1].length != 2 || !xs[1].unwritten {
		t.Fatal(e, xs)
	}
	first := uint64(xs[0].physical)
	unlinked := old
	unlinked.lsn = final.lsn - 3
	unlinked.links = 0
	part := unlinked
	part.size = 0
	part.count = 1
	part.lsn = final.lsn - 2
	part.body = rtHistoryExtent(0, first, 16, false)
	clear := part
	clear.lsn = final.lsn - 1
	clear.count = 0
	clear.body = nil
	expected, e := os.ReadFile(os.Getenv("DRE_RT_ORIGINAL"))
	if e != nil || len(expected) != 71047 {
		t.Fatal(e, len(expected))
	}
	lookup := func(seq []inode) *f.Object {
		t.Helper()
		s.hist[old.number] = seq
		s.rtUsage, e = s.claimsFor(ctx, s.d.rt, true)
		if e != nil {
			t.Fatal(e)
		}
		var cur uint64
		for {
			b, err := s.Next(ctx, cur, 2)
			if err != nil {
				t.Fatal(err)
			}
			for _, o := range b.Objects {
				if o.Key.Object == strconv.FormatUint(old.number, 10) {
					return &o
				}
			}
			if b.Done {
				return nil
			}
			if b.Next <= cur {
				t.Fatal(cur)
			}
			cur = b.Next
		}
	}
	for i, seq := range [][]inode{{final, part, old}, {final, part, unlinked, old}, {final, clear, unlinked, old}, {final, clear, part, unlinked, old}} {
		obj := lookup(seq)
		if obj == nil || obj.Size != old.size || obj.Status != f.Deleted || obj.Evidence[len(obj.Evidence)-1].Check != "XFS realtime retirement" {
			t.Fatal(i, obj)
		}
		view, err := vol.MapObject("test", *obj)
		if err != nil {
			t.Fatal(err)
		}
		got, ok, err := f.Exact(ctx, view, 0, obj.Size)
		if !ok || err != nil || !bytes.Equal(got, expected) {
			t.Fatal(i, ok, len(got), err)
		}
	}
	wrong := part
	wrong.body = rtHistoryExtent(0, first+4, 16, false)
	if lookup([]inode{final, wrong, old}) != nil {
		t.Fatal("moved prefix")
	}
	s.d.rtSpace.extents = nil
	blocked := lookup([]inode{final, part, old})
	if blocked == nil || len(blocked.Runs) == 0 {
		t.Fatal("missing coverage record")
	}
	for _, run := range blocked.Runs {
		if run.State != f.Missing {
			t.Fatal("occupied data", run)
		}
	}
	t.Log("four ordered transitions, conflicting prefix, occupied target")
}
