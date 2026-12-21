package catalog

import (
	"context"
	"errors"
	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"testing"
)

func FuzzFragmentOverlap(fz *testing.F) {
	fz.Add([]byte{4, 3, 0, 0, 0, 15, 2, 1, 2, 5, 0, 0})
	fz.Add([]byte{0, 16, 1, 2, 2, 32, 0, 4})
	fz.Fuzz(func(t *testing.T, seed []byte) {
		if len(seed) > 1024 {
			return
		}
		key := f.Key{Volume: "v", Object: "7", StorageVersion: "epoch"}
		o, e := f.FragmentObject(key, []f.Run{{Span: f.Span{Offset: 20, Length: 32}, State: f.Data, Member: "data", Physical: 60}}, "unbound")
		if e != nil {
			t.Fatal(e)
		}
		a := make([]bool, 32)
		var earlier []c.Candidate
		for i := 0; i+4 <= len(seed); i += 4 {
			at, n := int64(seed[i]%40), int64(seed[i+1]%24)+1
			x := c.Candidate{Driver: "demo", File: &c.Object{Key: key, Status: f.Deleted, Size: 20 + at + n, Runs: []c.Run{{Member: "data", State: f.Data, Physical: 60 + at, Span: f.Span{Offset: 20 + at, Length: n}}}}}
			switch seed[i+2] % 7 {
			case 0:
				for j := at; j < min(int64(len(a)), at+n); j++ {
					a[j] = true
				}
			case 1:
				x.File.Key.Volume = "different"
			case 2:
				x.Driver = "different"
			case 3:
				x.File.Key.StorageVersion = "newer"
			case 4:
				x.File.Runs[0].Member = "other"
			case 5:
				x.File.Runs[0].Physical++
			case 6:
				x.File.Runs[0].Offset++
			}
			earlier = append(earlier, x)
		}
		var coverage FragmentCoverage
		count, all, e := coverage.Restrict(context.Background(), "demo", c.Probe{VolumeID: "v"}, earlier, &o)
		if e != nil {
			t.Fatal(e)
		}
		var want int64
		for _, v := range a {
			if v {
				want++
			}
		}
		if count != want || all != (want == 32) {
			t.Fatal(count, want, all)
		}
		if all {
			return
		}
		if e = f.ValidateFragment(o); e != nil {
			t.Fatal(e)
		}
		for _, r := range o.Runs {
			for j := r.Offset; j < r.End(); j++ {
				if a[j] != (r.State == f.Missing) || r.State == f.Data && r.Physical != 60+r.Offset {
					t.Fatal(r, a)
				}
			}
		}
	})
}

func TestExcludeFinalBlockAndCancel(t *testing.T) {
	key := f.Key{Volume: "v", Object: "leaf"}
	o, e := f.FragmentObject(key, []f.Run{{Span: f.Span{Length: 16}, State: f.Data, Member: "data", Physical: 64}}, "unbound")
	if e != nil {
		t.Fatal(e)
	}
	old := []c.Candidate{{Driver: "demo", File: &c.Object{Key: key, Size: 11, Runs: []f.Run{{Member: "data", State: f.Data, Span: f.Span{Length: 11}, Physical: 64}}}}}
	p := c.Probe{VolumeID: "v", BlockSize: 8}
	var coverage FragmentCoverage
	n, all, e := coverage.Restrict(context.Background(), "demo", p, old, &o)
	if e != nil || n != 16 || !all {
		t.Fatal(n, all, e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, e = coverage.Restrict(ctx, "demo", p, old, &o); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
