package raw

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"reflect"
	"testing"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

func prepare(t testing.TB, p []byte, w c.Span, gaps []c.Span, chunk, bs int64, allow bool, maxSpans int) *Plan {
	t.Helper()
	v, e := content.NewSource(bytes.NewReader(p), "origin", c.ViewDescriptor{ID: "volume", Read: w}, gaps, chunk, 1<<28)
	if e != nil {
		t.Fatal(e)
	}
	b, e := New(v, bs, allow)
	if e != nil {
		t.Fatal(e)
	}
	b.maxSpans = maxSpans
	if e = v.Read(t.Context(), w, b.Add); e != nil {
		t.Fatal(e)
	}
	plan, e := b.Finish()
	if e != nil {
		t.Fatal(e)
	}
	if _, e = b.Finish(); !errors.Is(e, c.ErrRange) {
		t.Fatal("second finish", e)
	}
	return plan
}

func extract(t testing.TB, p *Plan) map[string][]byte {
	t.Helper()
	out := make(map[string][]byte)
	for _, file := range p.Artifacts() {
		var data []byte
		w := file.View.Descriptor().Read
		e := file.View.Read(t.Context(), w, func(b content.Piece) error {
			if b.Offset != int64(len(data)) || b.Length != int64(len(b.Bytes)) || b.State != c.Data {
				t.Fatal(b.Extent)
			}
			data = append(data, b.Bytes...)
			return nil
		})
		if e != nil || file.Expected != fmt.Sprintf("%x", sha256.Sum256(data)) || int64(len(data)) != file.Length {
			t.Fatal(file.Name, len(data), file.Length, e)
		}
		out[file.Name] = data
	}
	return out
}

func TestRawRuns(t *testing.T) {
	data := bytes.Repeat([]byte{0x87}, 2053)
	clear(data[512:1024])
	data[1548] = 0
	w := c.Span{Offset: 12, Length: 2041}
	gaps := []c.Span{{Offset: 1300, Length: 10}, {Offset: 1547, Length: 1}, {Offset: 1549, Length: 2}}
	direct := prepare(t, data, w, gaps, 1, 512, true, 64)
	repeat := prepare(t, data, w, gaps, 333, 512, true, 2)
	if direct.replay || !repeat.replay || repeat.spans != nil || direct.Summary() != repeat.Summary() {
		t.Fatal(direct.Summary(), repeat.Summary())
	}
	got := extract(t, direct)
	if !reflect.DeepEqual(got, extract(t, repeat)) {
		t.Fatal("window or memory dependent")
	}
	s := direct.Summary()
	if s.Blocks != 5 || s.Zero != 1 || s.Stored != 2 || s.Incomplete != 2 || s.DataBytes != 505 || s.MissingBytes != 13 || s.ZeroBytes != 513 || s.PartialBytes != 1010 {
		t.Fatal(s)
	}
	if string(got[c.RawIndexFile]) != "0 0\n4 500\n" || !bytes.Equal(got[c.RawDataFile], bytes.Repeat([]byte{0x87}, 505)) {
		t.Fatal(s)
	}
	want := "data 12 500 0\nzero 512 512 -1\npart 1024 276 0\ngap 1300 10 -1\npart 1310 237 276\ngap 1547 1 -1\nzero 1548 1 -1\ngap 1549 2 -1\npart 1551 497 513\ndata 2048 5 500\n"
	if string(got[c.RawMapFile]) != want || !bytes.Equal(got[c.RawPartFile], bytes.Repeat([]byte{0x87}, 1010)) {
		t.Fatal(string(got[c.RawMapFile]))
	}
	strict := prepare(t, data, w, gaps, 127, 512, false, 1)
	g := extract(t, strict)
	if len(g) != 3 || strict.summary.WithheldBytes != 1010 || !bytes.Equal(got[c.RawDataFile], g[c.RawDataFile]) {
		t.Fatal(strict.summary)
	}
	stop, cancel := context.WithCancel(t.Context())
	cancel()
	for _, plan := range []*Plan{direct, repeat} {
		for _, a := range plan.Artifacts() {
			w := a.View.Descriptor().Read
			emit := func(content.Piece) error { return c.ErrConflict }
			if err := a.View.Read(stop, w, emit); !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			if err := a.View.Read(t.Context(), w, emit); !errors.Is(err, c.ErrConflict) {
				t.Fatal(err)
			}
			w.Length--
			if err := a.View.Read(t.Context(), w, emit); !errors.Is(err, c.ErrRange) {
				t.Fatal(err)
			}
		}
	}
}

func TestRawBitmap(t *testing.T) {
	src := bytes.Repeat(append(bytes.Repeat([]byte{3}, 512), make([]byte, 512)...), 73)
	for _, w := range []c.Span{{Length: int64(len(src))}, {Offset: 7, Length: 72113}, {Offset: 1133, Length: 68032}} {
		original := prepare(t, src, w, nil, 337, 512, false, 1024)
		mapped := prepare(t, src, w, nil, 353, 512, false, 2)
		if mapped.bits == nil || mapped.spans != nil || mapped.replay || !reflect.DeepEqual(extract(t, original), extract(t, mapped)) {
			t.Fatal(mapped.Summary())
		}
		// A late loss cannot be encoded by a one-bit index.
		gaps := []c.Span{{Offset: w.End() - 2, Length: 1}}
		late := prepare(t, src, w, gaps, 617, 512, true, 2)
		want := prepare(t, src, w, gaps, 8192, 512, true, 1024)
		if late.bits != nil || !late.replay || !reflect.DeepEqual(extract(t, want), extract(t, late)) {
			t.Fatal(late.Summary())
		}
	}
}

func TestRejectUnattributed(t *testing.T) {
	w := c.Span{Length: 1}
	v, e := content.NewSource(bytes.NewReader([]byte{1}), "x", c.ViewDescriptor{ID: "v", Read: w}, nil, 1, 999)
	if e != nil {
		t.Fatal(e)
	}
	for _, bs := range []int64{-1, 0, 511, 513, 1000, 65537, math.MaxInt64} {
		if _, err := New(v, bs, false); !errors.Is(err, c.ErrRange) {
			t.Fatal(bs, err)
		}
	}
	b, e := New(v, 512, false)
	if e != nil {
		t.Fatal(e)
	}
	for _, state := range []c.State{c.Missing, c.Unreadable, c.Inferred, c.AssumedZero, c.Zero, c.Rebuilt, c.Decoded, "unknown"} {
		if e = b.Add(content.Piece{Extent: c.Extent{Span: w, State: state}, Bytes: []byte{7}}); !errors.Is(e, c.ErrIdentity) {
			t.Fatal(state, e)
		}
	}
	if _, err := b.Finish(); !errors.Is(err, c.ErrRange) {
		t.Fatal(err)
	}
}

func FuzzRawBlocks(f *testing.F) {
	for _, n := range []int{11, 512, 991, 4096} {
		f.Add(bytes.Repeat([]byte{3}, n), uint16(7), uint16(n-10), true)
		f.Add(make([]byte, n), uint16(0), uint16(n), false)
	}
	f.Fuzz(func(t *testing.T, src []byte, start, end uint16, partial bool) {
		if len(src) == 0 || len(src) > 32768 {
			return
		}
		n := int64(len(src))
		left, right := int64(start)%n, int64(end)%(n+1)
		var holes []c.Span
		if right > left {
			holes = []c.Span{{Offset: left, Length: right - left}}
		}
		w := c.Span{Length: n}
		a := prepare(t, src, w, holes, 251, 512, partial, 1024)
		b := prepare(t, src, w, holes, 4096, 512, partial, 0)
		if a.Summary() != b.Summary() || !reflect.DeepEqual(extract(t, a), extract(t, b)) {
			t.Fatal(a.Summary(), b.Summary())
		}
	})
}
