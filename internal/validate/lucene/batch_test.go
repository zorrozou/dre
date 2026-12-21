package lucene

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"math/rand/v2"
	"reflect"
	"testing"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/testkit"
)

func sourceFor(t *testing.T, data []byte, gaps []c.Span, window, budget int64) *content.Source {
	t.Helper()
	v, e := content.NewSource(bytes.NewReader(data), "test", c.ViewDescriptor{ID: "in", Read: c.Span{Length: int64(len(data))}}, gaps, window, budget)
	if e != nil {
		t.Fatal(e)
	}
	return v
}

func TestDenseEqualsStreaming(t *testing.T) {
	r := rand.New(rand.NewPCG(92, 101))
	const records = 16
	var starts, feet []int64
	for j := range records {
		start := int64(192 * j)
		starts = append(starts, start)
		feet = append(feet, start+80, start+176)
	}
	for j := range 512 {
		var data []byte
		for range records {
			b := testkit.Envelope(192)
			testkit.Seal(b[:96])
			testkit.Seal(b)
			switch r.IntN(12) {
			case 0:
				b[0] ^= 1
			case 1:
				b[4] = 200
			case 2:
				b[6] = 0xfe
			case 3:
				b[95] ^= 1
			case 4:
				b[191] ^= 1
			case 5:
				b[83] ^= 1
			case 6:
				b[87] ^= 1
			case 7:
				b[88] ^= 1
			case 8:
				b[179] ^= 1
			case 9:
				b[184] ^= 1
			}
			data = append(data, b...)
		}
		var gaps []c.Span
		for i := range starts {
			if r.IntN(3) == 0 {
				gaps = append(gaps, c.Span{Offset: starts[i] + r.Int64N(184), Length: 1 + r.Int64N(8)})
			}
		}
		limit := int64(25 + r.IntN(1000))
		view := sourceFor(t, data, gaps, 1+r.Int64N(1024), 0)
		check, e := prepare(t.Context(), view, starts, feet, limit)
		if e != nil {
			t.Fatal(e)
		}
		for _, off := range starts {
			want, e := Check(t.Context(), view, off, feet, limit)
			if e != nil {
				t.Fatal(e)
			}
			got, e := check(t.Context(), off)
			if e != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("round %d at %d limit %d gaps %v got %+v (%v), want %+v", j, off, limit, gaps, got, e, want)
			}
		}
	}
}

func TestManyFooters(t *testing.T) {
	ctx := t.Context()
	const count = 3000
	var feet []int64
	data := testkit.Envelope(128 + count*16 + 16)
	for i := range count {
		at := int64(128 + i*16)
		feet = append(feet, at)
		binary.BigEndian.PutUint32(data[at:], FooterMagic)
		for k := 4; k < 16; k++ {
			data[at+int64(k)] = 0
		}
	}
	last := int64(len(data) - 16)
	feet = append(feet, last)
	testkit.Seal(data)
	v := sourceFor(t, data, nil, 9, 0)
	out, e := Check(ctx, v, 0, feet, int64(len(data)))
	if e != nil || len(out) != 1 || out[0].Result != "passed" || out[0].End != int64(len(data)) {
		t.Fatal(e, len(out))
	}
	cut := sourceFor(t, data, []c.Span{{Offset: 77, Length: 1}}, 31, 0)
	if out, e := Check(ctx, cut, 0, feet, int64(len(data))); !errors.Is(e, c.ErrBudget) || out != nil {
		t.Fatal(e, len(out))
	}
	// Multiple valid prefixes, including an ending very far from the first.
	testkit.Seal(data[:144])
	testkit.Seal(data)
	v = sourceFor(t, data, nil, 12, 0)
	out, e = Check(ctx, v, 0, feet, int64(len(data)))
	if e != nil || len(out) != 2 || out[0].End != 144 || out[1].End != int64(len(data)) {
		t.Fatal(e, len(out))
	}
	if got, e := Check(ctx, v, 0, feet, 144); e != nil || len(got) != 1 || got[0].End != 144 {
		t.Fatal(e, len(got))
	}
	// A gap after a good prefix does not turn it into a later version.
	v = sourceFor(t, data, []c.Span{{Offset: 147, Length: 1}}, 31, 0)
	if got, e := Check(ctx, v, 0, feet, int64(len(data))); e != nil || len(got) != 1 || got[0].End != 144 {
		t.Fatal(e, len(got))
	}
}

func TestPreparationControls(t *testing.T) {
	data := testkit.Envelope(256)
	v := sourceFor(t, data, nil, 16, 80)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got, e := prepare(ctx, v, []int64{0}, []int64{240}, 256); e != context.Canceled || got != nil {
		t.Fatal(e)
	}
	for _, marks := range [][]int64{{1, 1}, {72, 50}, {-1}, {260}} {
		if _, e := prepare(t.Context(), v, marks, []int64{240}, 256); e != c.ErrCorrupt {
			t.Fatal(e)
		}
	}
	if v.ReadBytes() != 0 {
		t.Fatal(v.ReadBytes())
	}
	if got, e := prepare(t.Context(), v, []int64{0}, []int64{240}, 256); !errors.Is(e, c.ErrBudget) || got != nil || v.ReadBytes() != 80 {
		t.Fatal(e, v.ReadBytes())
	}
}

func TestInvalidTrailerDoesNotExtendBodyRead(t *testing.T) {
	data := testkit.Envelope(1 << 20)
	testkit.Seal(data[:128])
	binary.BigEndian.PutUint32(data[len(data)-12:], 1)
	v := sourceFor(t, data, nil, 31, 256)
	check, err := prepare(t.Context(), v, []int64{0}, []int64{112, int64(len(data) - 16)}, int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	out, err := check(t.Context(), 0)
	if err != nil || len(out) != 1 || out[0].Result != "passed" || out[0].End != 128 || v.ReadBytes() >= 256 {
		t.Fatal(out, err, v.ReadBytes())
	}
}
