package biff

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
	"testing/iotest"
)

func rec(t uint16, b []byte) []byte {
	h := le.AppendUint16(nil, t)
	return append(le.AppendUint16(h, uint16(len(b))), b...)
}
func begin(kind uint16) []byte {
	raw := make([]byte, 16)
	le.PutUint16(raw, 0x0600)
	le.PutUint16(raw[2:], kind)
	return rec(bof, raw)
}
func smallBook() []byte {
	b := begin(5)
	b = append(b, rec(codePage, []byte{0xb0, 4})...)
	b = append(b, bytes.Repeat(rec(xf, make([]byte, 20)), 16)...)
	ptr := len(b) + 4
	b = append(b, rec(boundSheet, []byte{0, 0, 0, 0, 0, 0, 1, 0, 'A'})...)
	b = append(b, rec(sst, []byte{2, 0, 0, 0, 2, 0, 0, 0, 3, 0, 0, 'a'})...)
	// A changed byte width, a surrogate pair split across records
	// and a fresh string beginning exactly at the next boundary.
	b = append(b, rec(more, []byte{1, 0x3d, 0xd8})...)
	b = append(b, rec(more, []byte{1, 0x00, 0xde})...)
	b = append(b, rec(more, []byte{1, 0, 0, 'b'})...)
	b = append(b, rec(eof, nil)...)
	le.PutUint32(b[ptr:], uint32(len(b)))
	b = append(b, begin(0x10)...)
	b = append(b, rec(wsBool, []byte{1, 0})...)
	b = append(b, rec(dimensions, []byte{0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 4, 0, 0, 0})...)
	b = append(b, rec(labelSST, make([]byte, 10))...)
	b = append(b, rec(labelSST, []byte{0, 0, 1, 0, 0, 0, 1, 0, 0, 0})...)
	b = append(b, rec(mulRK, []byte{0, 0, 2, 0, 0, 0, 2, 0, 0, 0, 0, 0, 6, 0, 0, 0, 3, 0})...)
	return append(b, rec(eof, nil)...)
}
func TestCheck(t *testing.T) {
	data := smallBook()
	n := int64(len(data))
	extra := append(bytes.Clone(data), 0x08, 0xe0)
	r := bytes.NewReader(extra)
	s, ok, e := Check(t.Context(), iotest.OneByteReader(r), n)
	if !ok || e != nil || s != (Stats{Sheets: 1, Records: 31, Cells: 4, Strings: 2}) || r.Len() != 2 {
		t.Fatal(s, ok, e, r.Len())
	}
	for i := int64(0); i < n; i++ {
		cur := bytes.NewReader(data)
		x, ok, e := Check(t.Context(), cur, i)
		if ok || e != nil || x != (Stats{}) || int64(cur.Len()) < n-i {
			t.Fatal(i, ok, e, x)
		}
	}
	for _, l := range []int64{n + 2, MaxStream + 1, -1} {
		if _, ok, e := Check(t.Context(), bytes.NewReader(extra), l); ok || e != nil {
			t.Fatal(l, ok, e)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, ok, e := Check(ctx, r, n); ok || e != context.Canceled {
		t.Fatal(ok, e)
	}
	fault := errors.New("unavailable")
	for i := 0; i < len(data); i++ {
		src := io.MultiReader(bytes.NewReader(data[:i]), iotest.ErrReader(fault))
		if _, ok, e := Check(t.Context(), src, n); ok || !errors.Is(e, fault) {
			t.Fatal(i, ok, e)
		}
	}
}

func TestCells(t *testing.T) {
	for tag, n := range map[uint16]int{blank: 6, number: 14, rk: 10, boolean: 8, labelSST: 10, formula: 22, mulBlank: 10, mulRK: 18} {
		b := make([]byte, n)
		if tag == mulBlank || tag == mulRK {
			b[n-2] = 1
		}
		for i := 0; i <= n; i++ {
			d := decoder{formats: 18, stats: Stats{Strings: 2}}
			g := grid{bottom: 65536, right: 256}
			if ok := d.cells(&g, tag, b[:i]); ok != (i == n) {
				t.Fatal(i, tag, ok)
			}
			if i == n && d.cells(&g, tag, b) {
				t.Fatal("repeated address", tag)
			}
		}
		for _, which := range []int{2, 4, n - 2} {
			x := bytes.Clone(b)
			le.PutUint16(x[which:], 0xffff)
			if which == n-2 && (tag == number || tag == rk) {
				continue
			}
			d := decoder{formats: 18, stats: Stats{Strings: 2}}
			if d.cells(&grid{bottom: 1, right: 2}, tag, x) {
				t.Fatal("accepted bad address, style or range", tag, which)
			}
		}
	}
}
func TestNames(t *testing.T) {
	mk := func(s string) []byte { return append([]byte{8, 0, 0, 0, 0, 0, byte(len(s)), 0}, s...) }
	d := decoder{size: 1024, names: map[string]bool{}, sheets: map[int64]bool{}}
	for _, bad := range [][]byte{mk(""), mk(":x"), mk("invalid'"), mk("'a"), mk("bad["), mk("z\\b"), mk("a?"), mk("a*"), mk("[]"), mk("a/b"), mk("abc\x03"), mk("abc\x00"), mk("12345678901234567890123456789012"), {9, 0, 0, 0, 0, 0, 1, 1, 0, 0xdc}} {
		if d.addSheet(bad) {
			t.Fatal(bad)
		}
	}
	lower := mk("sheet")
	lower[0]++
	if !d.addSheet(mk("SHEET")) || d.addSheet(lower) || d.addSheet(mk("other")) {
		t.Fatal("ambiguous reference")
	}
}
func FuzzWorkbook(f *testing.F) {
	b := smallBook()
	f.Add(uint16(0), []byte{9, 8})
	f.Add(uint16(len(b)-8), []byte{0xff, 0xff, 0xff})
	f.Add(uint16(421), []byte{2, 0, 0, 0})
	f.Fuzz(func(t *testing.T, at uint16, p []byte) {
		data := bytes.Clone(b)
		copy(data[int(at)%len(data):], p)
		r := bytes.NewReader(data)
		s, ok, e := Check(t.Context(), r, int64(len(data)))
		if e != nil || ok && (r.Len() != 0 || s.Sheets < 1 || s.Cells == 0 || s.Records < 1) || !ok && s != (Stats{}) {
			t.Fatal(s, ok, e)
		}
	})
}
