package xfs

import (
	"context"
	"errors"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestShortSurvey(t *testing.T) {
	chosen, e := (Driver{}).SelectMethods([]string{"truncated"})
	if e != nil {
		t.Fatal(e)
	}
	d := chosen.(truncatedDriver)
	x := secondaries()
	for _, end := range []int{1, 511, 512, 1535, toyStride, 2*toyStride + 1535, 2*toyStride + 1536, 80*1024 - 1, 80 * 1024, 3 * toyStride, 3*toyStride + 1535, 3*toyStride + 1536, len(x) - 1, len(x)} {
		v, _ := testGroups(t, x[:end])
		p, start, e := d.Prepare(t.Context(), v)
		if e != nil {
			t.Fatal(end, e)
		}
		yes := end >= 80*1024 && end < len(x)
		if (start != nil) != yes || (p.Matched && p.Unsupported == "") != yes {
			t.Fatal(end, p)
		}
		normal, e := d.Probe(t.Context(), v)
		if e != nil || normal != p {
			t.Fatal(end, p, normal, e)
		}
		if !yes {
			continue
		}
		s, e := start(t.Context())
		if e != nil || s == nil {
			t.Fatal(end, e)
		}
		b, e := s.Next(t.Context(), 0, 100)
		// These tiny toy groups contain no valid inode trees or log data.
		if e != nil || len(b.Objects) != 0 || !b.Done {
			t.Fatal(end, b, e)
		}
		if _, e = d.Open(t.Context(), v, p); e != nil {
			t.Fatal(end, e)
		}
		canceled, cancel := context.WithCancel(t.Context())
		cancel()
		if _, e = start(canceled); !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
		if _, e = d.Open(canceled, v, p); !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
		p.VolumeID = "other"
		if _, e = d.Open(t.Context(), v, p); !errors.Is(e, f.ErrCorrupt) {
			t.Fatal(e)
		}
	}
}

// The oracle uses only the physical end and the independent locations of
// three toy 512-byte sectors in each group. The log lives in AG 2 and its
// final byte must be present. A checked probe is never evidence of a file.
func FuzzShortGroups(fz *testing.F) {
	fz.Add(uint32(80*1024), byte(0), uint16(0))
	fz.Add(uint32(3*toyStride+1535), byte(1), uint16(1000))
	fz.Add(uint32(3*toyStride+1536), byte(3), uint16(1514))
	x := secondaries()
	fz.Fuzz(func(t *testing.T, bound uint32, mask byte, where uint16) {
		end := int(bound % uint32(len(x)))
		if end == 0 {
			end = 1
		}
		skip := int(mask % 4)
		var gaps []f.Span
		at := skip*toyStride + int(where)%1536
		if skip != 0 && at < end {
			gaps = append(gaps, f.Span{Offset: int64(at), Length: 1})
		}
		v, _ := testGroups(t, x[:end], gaps...)
		want := [4]bool{}
		count := 0
		for i := 1; i < 4; i++ {
			if i != skip && i*toyStride+1536 <= end {
				count++
				want[i] = true
			}
		}
		yes := end >= 80*1024 && count >= 2 && want[2]
		d := truncatedDriver{Driver{methods: standard, surviving: true, backup: true, truncated: true}}
		h := shortGeometry{length: int64(len(x)), stride: toyStride}
		state, e := d.inspect(t.Context(), v, h)
		if e != nil || (state.address != nil) != yes {
			t.Fatal(end, skip, where, e, state.proof)
		}
		if yes {
			if len(state.layout.remaining) != 4 || [4]bool(state.layout.remaining) != want || state.member.Size != int64(len(x)) {
				t.Fatal(state.layout.remaining, want)
			}
			_, ok, e := f.Exact(t.Context(), state.member.View, int64(end-1), 2)
			if e != nil || ok {
				t.Fatal("tail materialized", end, e)
			}
		}
	})
}
