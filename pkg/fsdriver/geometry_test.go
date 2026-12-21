package fsdriver

import (
	"bytes"
	"context"
	"errors"
	"math"
	"math/rand/v2"
	"testing"
)

func TestGeometryPrecheck(t *testing.T) {
	v, err := ReaderView("input", "v1", bytes.NewReader(make([]byte, 32)), 256<<20, nil)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	check := func(context.Context, GeometryCopy, []byte) ([]byte, string, error) {
		calls++
		return []byte("same"), "", nil
	}
	a := GeometryCopy{1, Span{Offset: 0, Length: 8}}
	for _, b := range []GeometryCopy{{1, Span{Offset: 8, Length: 8}}, {2, Span{Offset: 7, Length: 2}}, {2, Span{Offset: 8}}, {2, Span{Offset: math.MaxInt64, Length: 1}}, {2, Span{Offset: 256<<20 - 1, Length: 2}}} {
		if _, e := CheckGeometry(t.Context(), v, []GeometryCopy{a, b}, 2, check); !errors.Is(e, ErrRange) {
			t.Fatalf("%+v %v", b, e)
		}
	}
	var many []GeometryCopy
	for i := 0; i < 129; i++ {
		many = append(many, GeometryCopy{uint64(i), Span{Offset: int64(i) << 20, Length: 1 << 20}})
	}
	for _, items := range [][]GeometryCopy{many, make([]GeometryCopy, 65537), {{1, Span{Length: 1<<20 + 1}}}} {
		if _, e := CheckGeometry(t.Context(), v, items, 2, check); !errors.Is(e, ErrBudget) {
			t.Fatalf("len %d %v", len(items), e)
		}
	}
	if _, e := CheckGeometry(t.Context(), v, []GeometryCopy{a}, 1, check); !errors.Is(e, ErrRange) {
		t.Fatal(e)
	}
	if calls != 0 {
		t.Fatal(calls)
	}
}

func TestGeometryIsolation(t *testing.T) {
	data := make([]byte, 32)
	v, e := ReaderView("input", "v1", bytes.NewReader(data), 32, nil)
	if e != nil {
		t.Fatal(e)
	}
	items := []GeometryCopy{{0, Span{Length: 8}}, {1, Span{Offset: 8, Length: 8}}, {2, Span{Offset: 16, Length: 8}}}
	for _, mode := range []string{"cancel", "range", "both", "neither", "reuse", "oversize"} {
		ctx, cancel := context.WithCancel(t.Context())
		buf := []byte{0}
		input := append([]GeometryCopy(nil), items...)
		got, e := CheckGeometry(ctx, v, input, 2, func(_ context.Context, x GeometryCopy, b []byte) ([]byte, string, error) {
			input[2] = input[1]
			b[0] = 9
			if x.Slot == 2 {
				switch mode {
				case "cancel":
					cancel()
				case "range":
					return nil, "", ErrRange
				case "both":
					return buf, "ambiguous status", nil
				case "neither":
					return nil, "", nil
				case "reuse":
					buf[0] = 1
				case "oversize":
					return make([]byte, 1<<20+1), "", nil
				}
			}
			return buf, "", nil
		})
		cancel()
		if !bytes.Equal(data, make([]byte, 32)) {
			t.Fatal("mutated input")
		}
		if mode == "reuse" {
			if e != nil || !got.Conflict || got.Usable != 3 || len(got.Proofs) != 3 || got.LayoutSHA256 != "" || got.Proofs[2].Copy.Slot != 2 || got.Proofs[0].PageSHA256 != geometryDigest(data[:8]) {
				t.Fatal(got, e)
			}
			continue
		}
		want := map[string]error{"cancel": context.Canceled, "range": ErrRange, "both": ErrCorrupt, "neither": ErrCorrupt, "oversize": ErrBudget}[mode]
		if !errors.Is(e, want) || got.LayoutSHA256 != "" || len(got.Proofs) > 0 {
			t.Fatal(mode, got, e)
		}
	}
}

func TestGeometryReference(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	for n := 0; n < 10000; n++ {
		count := rng.IntN(16) + 1
		data := make([]byte, 4*count)
		var positions []GeometryCopy
		var gaps []Span
		var seen [3]bool
		accepted := 0
		for i := range count {
			positions = append(positions, GeometryCopy{uint64(i), Span{Offset: int64(4 * i), Length: 4}})
			code := rng.IntN(5)
			data[i*4] = byte(code)
			if code == 4 {
				gaps = append(gaps, Span{Offset: int64(4*i + 2), Length: 1})
			} else if code < 3 {
				seen[code] = true
				accepted++
			}
		}
		rng.Shuffle(count, func(i, j int) { positions[i], positions[j] = positions[j], positions[i] })
		v, e := ReaderView("image", "x", bytes.NewReader(data), int64(len(data)), gaps)
		if e != nil {
			t.Fatal(e)
		}
		minCopies := 2 + rng.IntN(5)
		r, e := CheckGeometry(t.Context(), v, positions, minCopies, func(_ context.Context, _ GeometryCopy, b []byte) ([]byte, string, error) {
			if b[0] == 3 {
				return nil, "invalid", nil
			}
			return b[:1], "", nil
		})
		distinct := 0
		for _, ok := range seen {
			if ok {
				distinct++
			}
		}
		if e != nil || len(r.Proofs) != count || r.Usable != accepted || r.Conflict != (distinct > 1) || (r.LayoutSHA256 != "") != (distinct == 1 && accepted >= minCopies) {
			t.Fatalf("case %d %+v %v", n, r, e)
		}
		for i, p := range r.Proofs {
			if p.Copy.Slot != uint64(i) || (data[i*4] == 4) != (p.Verdict == ReplicaUnavailable) || (data[i*4] == 3) != (p.Verdict == ReplicaRejected) {
				t.Fatal(n, i, p)
			}
		}
	}
}
