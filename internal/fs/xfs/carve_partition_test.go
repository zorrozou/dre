package xfs

import (
	"context"
	"errors"
	"fmt"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

func TestPartitionXFSRole(t *testing.T) {
	var cfg Driver
	if _, ok := u.ForFreeScan(cfg, 0); !ok {
		t.Fatal("default")
	}
	n := 0
	for _, name := range cfg.Methods() {
		d, e := cfg.SelectMethods([]string{name})
		if e != nil {
			t.Fatal(name, e)
		}
		if p, ok := d.(u.CarvePartitioner); ok && p.CarvePartition() != nil {
			t.Fatal(name)
		}
		_, ok := u.ForFreeScan(d, 1)
		if ok != (name == "v4-free") {
			t.Fatal(name, ok)
		}
		n++
	}
	fmt.Println("FC07a.10 roles", n)
}

func TestPartitionXFSReservations(t *testing.T) {
	ctx := t.Context()
	d := &disk{geometry: geometry{block: 1024, agblocks: 30, ags: 2, blocks: 56, logstart: 41, logblocks: 4}, groups: make([]ag, 2)}
	d.groups[1].system = []region{{0, 2}, {4, 9}, {23, 24}}
	q := u.Query{Member: "data", Span: f.Span{Offset: 31*1024 + 512, Length: 22 * 1024}}
	var unknown, free int64
	n := 0
	e := u.OverlayCarveMap(ctx, q.Span, "XFS model", 32, func(emit func(u.Observation) error) error {
		if e := emit(u.Observation{Span: q.Span, Kind: u.Free, Confirmed: true, Source: "synthetic space"}); e != nil {
			return e
		}
		return d.reportReserved(ctx, 1, q, "test", emit)
	}, func(r u.Observation) error {
		if r.Kind == u.Unknown && !r.Confirmed {
			unknown += r.Length
		} else if r.Kind == u.Free && r.Confirmed {
			free += r.Length
		} else {
			t.Fatal(r)
		}
		n++
		return nil
	})
	if e != nil || unknown != 10*1024 || free != 12*1024 || n != 7 {
		t.Fatal(e, unknown, free, n)
	}
	stop := errors.New("stop")
	seen := 0
	if e = d.reportReserved(ctx, 1, q, "test", func(u.Observation) error { seen++; return stop }); !errors.Is(e, stop) || seen != 1 {
		t.Fatal(e, seen)
	}
	run, cancel := context.WithCancel(ctx)
	cancel()
	if e = d.reportReserved(run, 1, q, "test", func(u.Observation) error { t.Fatal("canceled"); return nil }); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	fmt.Println("FC07a.10 reserved", n, free, unknown)
}
