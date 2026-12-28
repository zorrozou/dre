package carve_test

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/zorrozou/dre/internal/carve"
	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
)

func TestInvalidProbes(t *testing.T) {
	span := c.Span{Length: 30}
	v, e := content.NewSource(bytes.NewReader(make([]byte, 30)), "id", c.ViewDescriptor{ID: "data", Read: span}, nil, 1, 0)
	if e != nil {
		t.Fatal(e)
	}
	fn := func([]byte) bool { return true }
	for _, d := range []driver.Driver{
		{Header: "XY", ProbeMin: 1, ProbeSize: 5, Accept: fn}, {Header: "X", ProbeMin: 5, ProbeSize: 5, Accept: fn}, {Header: "X", ProbeMin: 1},
		{Header: "X", Offset: -1}, {Header: "X", Offset: 1 << 30},
		{Header: "X", ProbeSize: 257, Accept: fn}, {Header: "XX", ProbeSize: 1, Accept: fn},
		{Header: "X", Accept: fn}, {Header: "X", ProbeSize: 3},
		{Header: "X", Alternatives: []string{"Y", "X"}}, {Header: "X", Alternatives: []string{"Y", "Y"}}, {Header: "X", Alternatives: []string{"YZ"}}, {Header: "X", Alternatives: make([]string, 32)},
	} {
		if _, err := carve.Batch(t.Context(), v, span, 1, d); !errors.Is(err, c.ErrCorrupt) {
			t.Fatal(d, err)
		}
	}
	if v.ReadBytes() != 0 {
		t.Fatal("invalid rules read the source")
	}
}

func FuzzProbeWindow(f *testing.F) {
	f.Add([]byte("AAB0!AB1!BAB2!ABA"), byte(1), byte(2), byte(1), byte(9), byte(0))
	f.Add([]byte("AB0!AB1!AB2!"), byte(4), byte(4), byte(0), byte(255), byte(2))
	f.Add([]byte("ABAB!AB!A"), byte(0), byte(0), byte(0), byte(255), byte(0))
	f.Fuzz(func(t *testing.T, data []byte, chunk, batch, delta, skip, grant byte) {
		if len(data) < 1 || len(data) > 4096 {
			return
		}
		span := c.Span{Offset: int64(int(grant) % len(data))}
		span.Length = int64(len(data)) - span.Offset
		gap := int64(skip)
		var gaps []c.Span
		if gap >= span.Offset && gap < span.End() && skip != 255 {
			gaps = []c.Span{{Offset: gap, Length: 1}}
		}
		s, err := content.NewSource(bytes.NewReader(data), "id", c.ViewDescriptor{ID: "r", Read: span}, gaps, 1+int64(chunk)%32, 0)
		if err != nil {
			t.Fatal(err)
		}
		d := driver.Driver{Name: "probe", Header: "AB", Alternatives: []string{"BA", "AA"}, ProbeSize: 4, Offset: int64(delta), Accept: func(h []byte) bool { return len(h) == 4 && h[3] == '!' }}
		var expected []int64
		for i := span.Offset + d.Offset; i <= span.End()-4; i++ {
			if len(gaps) != 0 && gap >= i && gap < i+4 {
				continue
			}
			if (data[i] == 'A' && (data[i+1] == 'B' || data[i+1] == 'A') || data[i] == 'B' && data[i+1] == 'A') && data[i+3] == '!' {
				expected = append(expected, i-d.Offset)
			}
		}
		var m carve.Markers
		for cur := span.Offset; cur < span.End(); {
			n := min(int64(batch)+1, span.End()-cur)
			a, e := carve.Batch(context.Background(), s, c.Span{Offset: cur, Length: n}, len(expected)-m.Count(), d)
			if e != nil {
				t.Fatal(e)
			}
			if e = m.Merge(a); e != nil {
				t.Fatal(e)
			}
			cur += n
		}
		if len(m.Groups) != 1 || !slices.Equal(expected, m.Groups[0].Headers) || !slices.Equal(gaps, m.Gaps) {
			t.Fatalf("got %v expected %v gaps %v", m, expected, gaps)
		}
	})
}

func FuzzVariableProbe(f *testing.F) {
	f.Add([]byte("ABC!BCABC!ABC!"), byte(1), byte(1), byte(4), byte(0))
	f.Add([]byte("zzABC!ABC??AB!C!ABC!"), byte(17), byte(7), byte(255), byte(3))
	f.Add([]byte("ABCABCABC"), byte(1), byte(4), byte(5), byte(0))
	f.Fuzz(func(t *testing.T, data []byte, chunk, batch, missing, first byte) {
		if len(data) == 0 || len(data) > 4096 {
			return
		}
		start := int(first) % len(data)
		span := c.Span{Offset: int64(start), Length: int64(len(data) - start)}
		gap := int(missing)
		var gaps []c.Span
		if gap >= start && gap < len(data) && gap != 255 {
			gaps = []c.Span{{Offset: int64(gap), Length: 1}}
		} else {
			gap = len(data)
		}
		s, e := content.NewSource(bytes.NewReader(data), "id", c.ViewDescriptor{ID: "r", Read: span}, gaps, 1+int64(chunk)%24, 0)
		if e != nil {
			t.Fatal(e)
		}
		accept := func(p []byte) bool {
			return len(p) >= 3 && len(p) <= 11 && p[2] == 'C' && (len(p) < 4 || p[len(p)-1] != '?')
		}
		d := driver.Driver{Name: "check", Header: "AB", Alternatives: []string{"BB"}, ProbeMin: 3, ProbeSize: 11, Accept: accept}
		other := driver.Driver{Name: "long", Header: "never", ProbeSize: 31, Accept: func([]byte) bool { return false }}
		var want []int64
		for i := start; i < len(data); i++ {
			end := min(i+11, len(data))
			if i <= gap {
				end = min(end, gap)
			}
			if end-i >= 3 && (data[i] == 'A' || data[i] == 'B') && data[i+1] == 'B' && accept(data[i:end]) {
				want = append(want, int64(i))
			}
		}
		var m carve.Markers
		for pos := span.Offset; pos < span.End(); {
			n := min(int64(batch)+1, span.End()-pos)
			a, e := carve.Batch(t.Context(), s, c.Span{Offset: pos, Length: n}, len(want)-m.Count(), d, other)
			if e != nil {
				t.Fatal(e)
			}
			if e = m.Merge(a); e != nil {
				t.Fatal(e)
			}
			pos += n
		}
		if len(m.Groups) != 2 || !slices.Equal(m.Groups[0].Headers, want) || !slices.Equal(m.Gaps, gaps) {
			t.Fatalf("%v want %v gaps %v", m, want, gaps)
		}
	})
}
