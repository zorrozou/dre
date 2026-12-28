package catalog

import (
	"context"
	"errors"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Byte-level oracle: hard exclusions dominate overlaps independently of
// enumeration order. The final physical block may have an unknown tail.
func FuzzRepeatedExtents(seed *testing.F) {
	seed.Add([]byte{0, 10, 0, 0, 1, 1, 8, 5, 0})
	seed.Add([]byte{7, 4, 6, 3, 42, 9, 0, 1, 8, 2, 17, 3})
	seed.Add([]byte{})
	seed.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > 300 {
			return
		}
		const base = 128
		const width = 64
		const bs = 8
		key := f.Key{Volume: "v", Object: "leaf", StorageVersion: "snapshot"}
		var named, blocked [width]bool
		var list []c.Candidate
		for i := 0; i+3 <= len(raw); i += 3 {
			at := int64(raw[i]%8) * bs
			length := int64(raw[i+1]%51 + 1)
			mode := raw[i+2] % 12
			runs := []f.Run{}
			if at > 0 {
				runs = append(runs, f.Run{Span: f.Span{Length: at}, State: f.Zero})
			}
			runs = append(runs, f.Run{Member: "data", State: f.Data, Physical: base + at, Span: f.Span{Offset: at, Length: length}})
			file := &c.Object{Key: key, Status: f.Deleted, Size: at + length, Runs: runs}
			d := "ext4"
			switch mode {
			case 0:
				file.Status = f.Historical
			case 1:
				file.Status = f.Live
			case 2:
				file.Unresolved = "unknown ownership"
			case 3:
				file.RequireDigest = true
			case 4:
				file.RequirePartial = true
			case 5:
				file.Key.Volume = "other"
			case 6:
				file.Key.StorageVersion = "another"
			case 7:
				runs[len(runs)-1].Physical++
			case 8:
				runs[len(runs)-1].Member = "other"
			case 9:
				d = "other"
			case 10:
				if at > 0 {
					runs[0].State = f.Missing
				} else {
					file.Unresolved = "missing"
				}
			}
			list = append(list, c.Candidate{Driver: d, File: file})
			if mode >= 5 && mode < 10 {
				continue
			}
			for j := at; j < min(width, at+(length+bs-1)/bs*bs); j++ {
				named[j] = true
				if mode != 0 && mode != 11 || j >= at+length {
					blocked[j] = true
				}
			}
		}
		probe := c.Probe{VolumeID: "v", BlockSize: bs}
		for _, keep := range []bool{false, true} {
			o, e := f.FragmentObject(key, []f.Run{{Member: "data", State: f.Data, Physical: base, Span: f.Span{Length: width}}}, "one")
			if e != nil {
				t.Fatal(e)
			}
			var index FragmentCoverage
			n, same, all, e := index.RestrictRepeated(t.Context(), "ext4", probe, list, &o, keep)
			if e != nil {
				t.Fatal(e)
			}
			var lost, rep int64
			for j := 0; j < width; j++ {
				if blocked[j] || !keep && named[j] {
					lost++
				} else if named[j] {
					rep++
				}
			}
			if lost != n || rep != same || all != (n == width) || o.RepeatedBytes != rep {
				t.Fatalf("keep=%t lost %d/%d shared %d/%d", keep, n, lost, same, rep)
			}
			if all {
				continue
			}
			if e = f.ValidateFragment(o); e != nil {
				t.Fatal(e)
			}
			for _, r := range o.Runs {
				for j := r.Offset; j < r.End(); j++ {
					protected := blocked[j] || !keep && named[j]
					if (r.State == f.Missing) != protected || !protected && r.Physical != base+r.Offset {
						t.Fatal(j, r)
					}
				}
			}
		}
	})
}

func TestRepeatedFragmentsCancelAndScope(t *testing.T) {
	k := f.Key{Volume: "a", Object: "leaf"}
	o, err := f.FragmentObject(k, []f.Run{{Member: "data", State: f.Data, Physical: 80, Span: f.Span{Offset: 32, Length: 16}}}, "orphan")
	if err != nil {
		t.Fatal(err)
	}
	old := o
	p := c.Probe{VolumeID: "a", BlockSize: 8}
	earlier := []c.Candidate{{Driver: "ext4", File: &old}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var index FragmentCoverage
	if _, _, _, e := index.RestrictRepeated(ctx, "ext4", p, earlier, &o, true); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	index = FragmentCoverage{}
	n, repeated, all, e := index.RestrictRepeated(t.Context(), "ext4", p, earlier, &o, true)
	if e != nil || n != 0 || repeated != 16 || all {
		t.Fatal(n, repeated, all, e)
	}
	if _, _, _, e = index.RestrictRepeated(t.Context(), "ext4", p, earlier, &o, true); !errors.Is(e, c.ErrCorrupt) {
		t.Fatal("driver counts must not be trusted", e)
	}
	o = old
	earlier[0].Driver = "demo"
	index = FragmentCoverage{}
	if n, same, skip, e := index.RestrictRepeated(t.Context(), "demo", p, earlier, &o, true); e != nil || n != 16 || same != 0 || !skip {
		t.Fatal(n, same, skip, e)
	}
}
