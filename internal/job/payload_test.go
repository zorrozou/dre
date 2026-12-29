package job

import (
	"errors"
	"math"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

func TestPayloadInvalid(t *testing.T) {
	for _, a := range [][]c.Span{
		nil, {{Length: 0}}, {{Offset: 1, Length: 3}}, {{Length: 3}}, {{Length: 5}},
		{{Length: 2}, {Offset: 1, Length: 3}}, {{Length: 1}, {Offset: 2, Length: 2}},
		{{Length: 1}, {Offset: 1, Length: math.MaxInt64}},
	} {
		x := c.Candidate{Region: c.Span{Length: 4}}
		for _, v := range a {
			x.Content = append(x.Content, c.Extent{Span: v, State: c.Zero})
		}
		if _, err := newPayloadCursor(&x); !errors.Is(err, c.ErrCorrupt) {
			t.Fatal(a, err)
		}
	}
	for _, s := range []c.State{c.Missing, c.Unreadable, c.Inferred, c.AssumedZero, c.Rebuilt, c.Decoded, "invalid"} {
		v := c.Span{Length: 4}
		cur := payloadCursor{[]c.Extent{{Span: v, State: s}}}
		if _, _, _, e := cur.prefix(v, 0, 0); !errors.Is(e, c.ErrCorrupt) {
			t.Fatal(s, e)
		}
	}
	cur := payloadCursor{}
	for _, v := range []c.Span{{Offset: -1}, {Length: -1}, {Offset: 1, Length: math.MaxInt64}} {
		if _, _, _, e := cur.prefix(v, 1, 1); !errors.Is(e, c.ErrRange) {
			t.Fatal(v, e)
		}
	}
	if _, _, _, e := cur.prefix(c.Span{}, -1, 1); !errors.Is(e, c.ErrRange) {
		t.Fatal(e)
	}
	if _, _, _, e := cur.prefix(c.Span{}, 1, -1); !errors.Is(e, c.ErrRange) {
		t.Fatal(e)
	}
}

func FuzzPayloadPrefix(f *testing.F) {
	f.Add([]byte{0, 3, 2, 1, 2, 5}, uint16(0), uint16(11), uint16(5), uint16(1))
	f.Add([]byte{1, 5, 1, 1, 1, 2}, uint16(1), uint16(32), uint16(33), uint16(0))
	f.Add([]byte{}, uint16(0), uint16(0), uint16(0), uint16(0))
	f.Fuzz(func(t *testing.T, raw []byte, start, width, logical, data uint16) {
		if len(raw) > 256 {
			return
		}
		var x c.Candidate
		var charges []int64
		for _, b := range raw {
			n := int64(b>>1) + 1
			state := c.Data
			if b&1 != 0 {
				state = c.Zero
			}
			x.Content = append(x.Content, c.Extent{State: state, Span: c.Span{Offset: x.Region.Length, Length: n}})
			for i := int64(0); i < n; i++ {
				charges = append(charges, 1-int64(b&1))
			}
			x.Region.Length += n
		}
		cur, err := newPayloadCursor(&x)
		if err != nil {
			t.Fatal(err)
		}
		a := int64(start) % (x.Region.Length + 1)
		b := min(x.Region.Length, a+int64(width))
		// Exercise a partial first interval and then continue at an arbitrary
		// boundary. The oracle never examines the encoder's chosen extents.
		for _, s := range []c.Span{{Offset: a, Length: b - a}, {Offset: b, Length: x.Region.Length - b}} {
			cap := int64(data)
			limit := int64(logical)
			total, n, used, e := cur.prefix(s, limit, cap)
			if e != nil {
				t.Fatal(e)
			}
			var want, fit, paid int64
			blocked := false
			for _, price := range charges[s.Offset:s.End()] {
				want += price
				if fit == limit || paid+price > cap {
					blocked = true
				}
				if !blocked {
					fit++
					paid += price
				}
			}
			if total != want || n != fit || used != paid {
				t.Fatalf("range=%v want=(%d,%d,%d) got=(%d,%d,%d)", s, want, fit, paid, total, n, used)
			}
		}
	})
}
