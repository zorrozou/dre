package fsdriver_test

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"sync"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func packed(t *testing.T, b []byte) []byte {
	t.Helper()
	var data bytes.Buffer
	w := zlib.NewWriter(&data)
	if _, e := w.Write(b); e != nil {
		t.Fatal(e)
	}
	if e := w.Close(); e != nil {
		t.Fatal(e)
	}
	return data.Bytes()
}
func metadataSource(t *testing.T, r io.ReaderAt, n int, gaps []f.Span) f.Volume {
	t.Helper()
	v, e := f.ReaderView("a", "1", r, int64(n), gaps)
	if e != nil {
		t.Fatal(e)
	}
	vol, e := f.NewVolume("volume", "1", []f.Member{{ID: "a", Role: "data", Version: "1", Size: int64(n), View: v}})
	if e != nil {
		t.Fatal(e)
	}
	return vol
}
func newPage(t *testing.T, data []byte, gaps []f.Span, lim f.PageLimits) (*f.PageReader, f.Unit) {
	t.Helper()
	v := metadataSource(t, bytes.NewReader(data), len(data), gaps)
	r, e := f.NewPageReader(v, lim)
	if e != nil {
		t.Fatal(e)
	}
	return r, f.Unit{Codec: "zlib", DecodedSize: 8192, MinDecoded: 1, Inputs: []f.EncodedRange{{Member: "a", Length: int64(len(data))}}}
}

func TestMetadataIsolation(t *testing.T) {
	ctx := t.Context()
	data := packed(t, bytes.Repeat([]byte("ab"), 1017))
	r, u := newPage(t, data, nil, f.PageLimits{Units: 3, Expansion: 3 * 8192, Retain: 3500})
	v, e := r.Open(ctx, "one", u, false)
	if e != nil || v.Descriptor().Read.Length != 2034 {
		t.Fatal(v, e)
	}
	desc := v.Descriptor()
	desc.Parents[0] = "changed"
	if v.Descriptor().Parents[0] == "changed" {
		t.Fatal("shared descriptor")
	}
	piece := f.Span{Offset: 17, Length: 4}
	e = v.Read(ctx, piece, func(p f.Piece) error {
		if string(p.Bytes) != "baba" || len(p.Decoding.Inputs) != 1 || p.Decoding.OutputOffset != 17 {
			t.Fatal(p)
		}
		p.Bytes[0] = 0
		p.Decoding.Inputs[0].Physical = 99
		p.Decoding.OutputSHA256 = ""
		return nil
	})
	if e != nil {
		t.Fatal(e)
	}
	again, e := r.Open(ctx, "one", u, false)
	if e != nil || r.Stats().Hits != 1 {
		t.Fatal(r.Stats(), e)
	}
	stop := errors.New("halt")
	if e = again.Read(ctx, piece, func(p f.Piece) error {
		if string(p.Bytes) != "baba" || p.Decoding.Inputs[0].Physical != 0 || p.Decoding.OutputSHA256 == "" {
			t.Fatal("shared buffers")
		}
		return stop
	}); e != stop {
		t.Fatal(e)
	}
	later, e := r.Open(ctx, "two", u, false)
	if e != nil || later.Descriptor().ID == v.Descriptor().ID {
		t.Fatal(e)
	}
	historic, e := r.Open(ctx, "two", u, true)
	if e != nil || historic.Descriptor().ID == later.Descriptor().ID {
		t.Fatal(e)
	}
	if s := r.Stats(); s.Entries != 1 || s.Evictions != 2 || s.Reserved != 3*8192 || s.Retained > 3500 {
		t.Fatal(s)
	}
	if _, e = r.Open(ctx, "one", u, false); e != f.ErrBudget {
		t.Fatal("evicted", e)
	}
	if b, ok, e := f.Exact(ctx, v, 0, 4); e != nil || !ok || string(b) != "abab" {
		t.Fatal("eviction changed held view", e)
	}
	if e = v.Read(ctx, f.Span{Offset: 2033, Length: 2}, func(p f.Piece) error { return nil }); e != f.ErrRange {
		t.Fatal(e)
	}
}

func TestMetadataInvalid(t *testing.T) {
	ctx := t.Context()
	data := packed(t, []byte("original"))
	lim := f.PageLimits{Units: 5, Expansion: 8192, Retain: 65536}
	broken := bytes.Clone(data)
	broken[len(broken)-1] ^= 1
	for _, tc := range []struct {
		stored []byte
		gaps   []f.Span
		want   error
	}{
		{data, []f.Span{{Offset: 1, Length: 1}}, f.ErrGap},
		{broken, nil, f.ErrCorrupt},
		{append(bytes.Clone(data), byte(0)), nil, f.ErrCorrupt},
		{packed(t, make([]byte, 8193)), nil, f.ErrCorrupt},
		{packed(t, nil), nil, f.ErrCorrupt},
	} {
		r, u := newPage(t, tc.stored, tc.gaps, lim)
		if page, e := r.Open(ctx, "scope", u, false); page != nil || !errors.Is(e, tc.want) {
			t.Fatal(e, tc.want)
		}
		if _, e := r.Open(ctx, "scope", u, false); e != f.ErrBudget || r.Stats().Entries != 0 {
			t.Fatal("failed decode charged", e)
		}
	}
	r, u := newPage(t, data, nil, lim)
	skipped := u
	skipped.Skip = 1
	for _, invalid := range []f.Unit{{}, skipped, {Codec: "unknown", Inputs: u.Inputs, DecodedSize: 1}} {
		if _, e := r.Open(ctx, "scope", invalid, false); e != f.ErrRange {
			t.Fatal(e)
		}
	}
	if _, e := r.Open(ctx, "", u, false); e != f.ErrRange {
		t.Fatal(e)
	}
	if r.Stats().Loads != 0 {
		t.Fatal("charged invalid descriptor")
	}
	lz := append(binary.LittleEndian.AppendUint16(nil, 0x3002), "abc"...)
	r, u = newPage(t, lz, nil, lim)
	u.Codec = "lznt1"
	v, e := r.Open(ctx, "scope", u, false)
	if e != nil {
		t.Fatal(e)
	}
	if b, ok, e := f.Exact(ctx, v, 0, 3); !ok || e != nil || string(b) != "abc" {
		t.Fatal(e)
	}
}

type blockedLoader struct {
	data             []byte
	entered, release chan struct{}
	once             sync.Once
}

func (b *blockedLoader) ReadAt(dst []byte, off int64) (int, error) {
	b.once.Do(func() { close(b.entered) })
	<-b.release
	return bytes.NewReader(b.data).ReadAt(dst, off)
}
func TestConcurrentPageReader(t *testing.T) {
	ctx := t.Context()
	data := packed(t, []byte("one"))
	input := &blockedLoader{data: data, entered: make(chan struct{}), release: make(chan struct{})}
	v := metadataSource(t, input, len(data), nil)
	u := f.Unit{Codec: "zlib", Inputs: []f.EncodedRange{{Member: "a", Length: int64(len(data))}}, DecodedSize: 3}
	r, e := f.NewPageReader(v, f.PageLimits{Units: 1, Expansion: 3, Retain: 65536})
	if e != nil {
		t.Fatal(e)
	}
	loaders := make(chan error, 32)
	for i := 0; i < 32; i++ {
		go func() {
			page, e := r.Open(ctx, "s", u, false)
			if e == nil {
				e = page.Read(ctx, f.Span{Length: 3}, func(p f.Piece) error {
					if string(p.Bytes) != "one" {
						return f.ErrCorrupt
					}
					p.Bytes[0] = 0
					p.Decoding.Inputs[0].Physical = 100
					return nil
				})
			}
			loaders <- e
		}()
	}
	<-input.entered
	c, cancel := context.WithCancel(ctx)
	cancelled := make(chan error, 1)
	go func() { _, e := r.Open(c, "s", u, false); cancelled <- e }()
	cancel()
	if e = <-cancelled; e != context.Canceled {
		t.Fatal(e)
	}
	close(input.release)
	for i := 0; i < 32; i++ {
		if e = <-loaders; e != nil {
			t.Fatal(e)
		}
	}
	if stats := r.Stats(); stats.Loads != 1 || stats.Hits != 31 || stats.Entries != 1 {
		t.Fatal(stats)
	}
}

func TestPageBudgetAndContent(t *testing.T) {
	ctx := t.Context()
	a := packed(t, []byte("first"))
	b := packed(t, []byte("later"))
	data := bytes.Join([][]byte{a, b}, nil)
	r, u := newPage(t, data, nil, f.PageLimits{Units: 4, Expansion: 4 * 8192, Retain: 0})
	u.Inputs[0].Length = int64(len(a))
	for i, s := range []string{"first", "first", "later", "later"} {
		if i == 2 {
			u.Inputs[0].Physical = int64(len(a))
			u.Inputs[0].Length = int64(len(b))
		}
		v, e := r.Open(ctx, "tree", u, false)
		if e != nil {
			t.Fatal(e)
		}
		text, ok, e := f.Exact(ctx, v, 0, 5)
		if !ok || e != nil || string(text) != s {
			t.Fatal(text, e)
		}
	}
	if s := r.Stats(); s.Loads != 4 || s.Hits != 0 || s.Entries != 0 || s.Retained != 0 {
		t.Fatal(s)
	}
	r, u = newPage(t, data, nil, f.PageLimits{Units: 4, Expansion: 4 * 8192, Retain: 1 << 20})
	u.Inputs[0].Length = int64(len(a))
	old, e := r.Open(ctx, "same", u, false)
	if e != nil {
		t.Fatal(e)
	}
	u.Inputs[0].Physical = int64(len(a))
	u.Inputs[0].Length = int64(len(b))
	later, e := r.Open(ctx, "same", u, false)
	if e != nil {
		t.Fatal(e)
	}
	if old.Descriptor().Version == later.Descriptor().Version {
		t.Fatal("same version")
	}
	u.MinDecoded = 6
	if _, e = r.Open(ctx, "same", u, false); e != f.ErrCorrupt {
		t.Fatal("invalid minimum reused", e)
	}
	u.MinDecoded = 0
	if _, e = r.Open(ctx, "same", u, false); e != f.ErrCorrupt {
		t.Fatal("exact size reused", e)
	}
	if r.Stats().Entries != 2 {
		t.Fatal(r.Stats())
	}
}

func FuzzMetadata(fz *testing.F) {
	fz.Add([]byte{2, 0x30, 'a', 'b', 'c'}, uint16(3), true)
	fz.Add([]byte{120, 156, 75, 76, 74, 6, 0, 2, 77, 1, 39}, uint16(17), false)
	fz.Fuzz(func(t *testing.T, data []byte, n uint16, lz bool) {
		if len(data) == 0 || len(data) > 16384 {
			return
		}
		size := int64(n) + 1
		r, u := newPage(t, data, nil, f.PageLimits{Units: 1, Expansion: size, Retain: 1 << 20})
		if lz {
			u.Codec = "lznt1"
		}
		u.DecodedSize = size
		v, e := r.Open(t.Context(), "test", u, false)
		if e != nil {
			if v != nil || r.Stats().Entries != 0 {
				t.Fatal("failed object retained")
			}
			if !errors.Is(e, f.ErrCorrupt) && !errors.Is(e, f.ErrRange) {
				t.Fatal(e)
			}
			return
		}
		w := v.Descriptor().Read
		if !w.Valid() || w.Offset != 0 || w.Length > size {
			t.Fatal(w)
		}
		if e = v.Read(t.Context(), w, func(p f.Piece) error {
			if p.State != f.Decoded || p.Decoding.ActualSize != w.Length || p.Decoding.OutputSHA256 == "" || p.Decoding.EncodedSize != int64(len(data)) {
				t.Fatal(p)
			}
			return nil
		}); e != nil {
			t.Fatal(e)
		}
	})
}
