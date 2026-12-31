package xfs

import (
	"context"
	"errors"
	"math"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

func TestV4GuardLogRoot(t *testing.T) {
	for _, n := range []int{1, 4, 6} {
		for _, size := range []int{120, 192} {
			disk := make([]byte, size)
			log := make([]byte, 24+16*n)
			copy(log, "BMAP")
			be.PutUint16(disk, 1)
			be.PutUint16(disk[2:], uint16(n))
			copy(log[4:], disk[:4])
			for _, i := range []int{8, 16} {
				be.PutUint64(log[i:], math.MaxUint64)
			}
			cap := (size - 4) / 16
			for i := 0; i < n; i++ {
				a, b := uint64(i*77), uint64(701+i)
				be.PutUint64(disk[4+8*i:], a)
				be.PutUint64(disk[4+8*(cap+i):], b)
				be.PutUint64(log[24+8*i:], a)
				be.PutUint64(log[24+8*(n+i):], b)
			}
			if !matchesV4Root(disk, log) {
				t.Fatal(n, size)
			}
			for i := range log {
				if matchesV4Root(disk, log[:i]) {
					t.Fatal("short root", n, size, i)
				}
				log[i] ^= 1
				if matchesV4Root(disk, log) {
					t.Fatal("changed log byte", n, size, i)
				}
				log[i] ^= 1
			}
			if matchesV4Root(disk, append(log, 0)) {
				t.Fatal("unaccounted bytes")
			}
			if matchesV4Root(disk[:19], log) {
				t.Fatal("no room for a pointer")
			}
			disk[4+8*(cap+n)-1] ^= 1
			if matchesV4Root(disk, log) {
				t.Fatal("last pointer changed")
			}
		}
	}
}
func TestV4GuardScope(t *testing.T) {
	ctx := t.Context()
	m, e := (Driver{}).SelectMethods([]string{"v4-free"})
	if e != nil {
		t.Fatal(e)
	}
	if g, ok := m.(u.PartitionGuard); !ok || !g.OrderedCarveAllocation() {
		t.Fatal("missing allocation partition")
	}
	g, ok := m.(u.CarveGuard)
	if !ok {
		t.Fatal("missing claim pass")
	}
	if _, ok := u.ForInspection(m, true); ok {
		t.Fatal("map-only guard is not an inspection method")
	}
	for _, k := range []string{"v4", "v4-primary", "v4-owners", "standard"} {
		old, e := (Driver{}).SelectMethods([]string{k})
		if e != nil {
			t.Fatal(e)
		}
		if _, ok := old.(u.CarveGuard); ok {
			t.Fatal("unexpected guard", k)
		}
	}
	check := m.(f.MultiDevice).ValidateMembers
	data := f.Slot{ID: "data", Role: "data", Size: 4096}
	if e := check([]f.Slot{data}); e != nil {
		t.Fatal(e)
	}
	for _, bad := range [][]f.Slot{nil, {data, data}, {{ID: "other", Role: "data", Size: 4096}}, {{ID: "data", Role: "xfs-log", Size: 4096}}, {{ID: "data", Role: "data", Size: 4096, Missing: true}}} {
		if e := check(bad); !errors.Is(e, f.ErrRange) {
			t.Fatal(bad, e)
		}
	}
	bad := &v4Exclusions{problem: "incomplete log"}
	b, e := bad.Next(ctx, 0, 1)
	if e != nil || !b.Done || len(b.Issues) != 1 || len(b.Objects) != 0 {
		t.Fatal(b, e)
	}
	calls := 0
	stop := errors.New("halt")
	emit := func(f.Span) error { calls++; return stop }
	if e := g.CarveClaims(ctx, bad, emit); !errors.Is(e, f.ErrCorrupt) || calls != 0 {
		t.Fatal(e, calls)
	}
	good := &v4Exclusions{checked: true, ranges: []f.Span{{Length: 4096}, {Offset: 8192, Length: 4096}}}
	if e := g.CarveClaims(ctx, good, emit); e != stop || calls != 1 {
		t.Fatal(e, calls)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if e := g.CarveClaims(cancelled, good, emit); !errors.Is(e, context.Canceled) || calls != 1 {
		t.Fatal(e, calls)
	}
	b, e = good.Next(ctx, 0, 1)
	if e != nil || !b.Done || len(b.Issues)+len(b.Objects) != 0 {
		t.Fatal(b, e)
	}
}
