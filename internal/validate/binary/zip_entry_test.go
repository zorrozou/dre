package binary_test

import (
	"bytes"
	"compress/flate"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"math"
	"testing"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	bin "github.com/zorrozou/dre/internal/validate/binary"
)

func localRecord(raw []byte, method uint16, wide bool) []byte {
	var compressed bytes.Buffer
	if method == 8 {
		w, _ := flate.NewWriter(&compressed, flate.BestSpeed)
		if _, e := w.Write(raw); e != nil {
			panic(e)
		}
		if e := w.Close(); e != nil {
			panic(e)
		}
	} else {
		compressed.Write(raw)
	}
	name := []byte("../old/name")
	b := make([]byte, 30)
	le := binary.LittleEndian
	copy(b, bin.ZIPLocal)
	le.PutUint16(b[4:], 20)
	le.PutUint16(b[8:], method)
	le.PutUint32(b[14:], crc32.ChecksumIEEE(raw))
	le.PutUint32(b[18:], uint32(compressed.Len()))
	le.PutUint32(b[22:], uint32(len(raw)))
	le.PutUint16(b[26:], uint16(len(name)))
	b = append(b, name...)
	if wide {
		le.PutUint16(b[4:], 45)
		le.PutUint16(b[28:], 20)
		le.PutUint64(b[18:], math.MaxUint64)
		b = le.AppendUint16(b, 1)
		b = le.AppendUint16(b, 16)
		b = le.AppendUint64(b, uint64(len(raw)))
		b = le.AppendUint64(b, uint64(compressed.Len()))
	}
	return append(b, compressed.Bytes()...)
}

func TestZIPEntry(t *testing.T) {
	raw := bytes.Repeat([]byte("readable record"), 29)
	for _, method := range []uint16{0, 8} {
		for _, wide := range []bool{false, true} {
			b := localRecord(raw, method, wide)
			if !bin.ZIPEntryHeader(b[:30]) || bin.ZIPEntryHeader(b[:29]) {
				t.Fatal("header")
			}
			for i := int64(1); i <= int64(len(b)); i++ {
				q := c.Request{MaxRecord: i, MaxExpanded: int64(len(raw))}
				view := testView(append(bytes.Clone(b), b...), 0, 0)
				result, e := bin.ZIPEntry(t.Context(), view, 0, nil, q)
				if e != nil || len(result) > 1 {
					t.Fatal(e, result)
				}
				if i < int64(len(b)) {
					if len(result) != 0 && result[0].Bounded() {
						t.Fatal(i, result)
					}
				} else if len(result) != 1 || result[0].Result != "passed" || result[0].End != i || result[0].Codec != "zip-entry" {
					t.Fatal(i, result)
				}
			}
			q := c.Request{MaxRecord: int64(len(b)), MaxExpanded: int64(len(raw)) - 1}
			result, e := bin.ZIPEntry(t.Context(), testView(b, 0, 0), 0, nil, q)
			if e != nil || len(result) != 1 || result[0].Bounded() {
				t.Fatal(e, result)
			}
			q.MaxExpanded++
			for _, pos := range []int{0, 4, 6, 8, 14, 18, 22, 26, 28, 30} {
				damaged := bytes.Clone(b)
				if pos == 30 {
					damaged[pos] = 0
				} else {
					damaged[pos] ^= 128
				}
				got, e := bin.ZIPEntry(t.Context(), testView(damaged, 0, 0), 0, nil, q)
				if e != nil || len(got) > 0 && got[0].Bounded() {
					t.Fatal(pos, e, got)
				}
			}
			stopped, cancel := context.WithCancel(t.Context())
			cancel()
			if _, e := bin.ZIPEntry(stopped, testView(b, 0, 0), 0, nil, q); !errors.Is(e, context.Canceled) {
				t.Fatal(e)
			}
			if _, e := bin.ZIPEntry(t.Context(), testView(b, 0, 29), 0, nil, q); !errors.Is(e, c.ErrBudget) {
				t.Fatal(e)
			}
			for _, at := range []int64{0, 29, 31, int64(len(b) - 3)} {
				v, e := content.NewSource(bytes.NewReader(b), "disk", c.ViewDescriptor{ID: "disk", Read: c.Span{Length: int64(len(b))}}, []c.Span{{Offset: at, Length: 1}}, 17, 0)
				if e != nil {
					t.Fatal(e)
				}
				result, e := bin.ZIPEntry(t.Context(), v, 0, nil, q)
				if e != nil || len(result) > 0 && result[0].Bounded() {
					t.Fatal(at, e, result)
				}
			}
		}
	}
}

func streamed(raw []byte, wide, signed bool) []byte {
	b := localRecord(raw, 8, wide)
	le := binary.LittleEndian
	le.PutUint16(b[6:], 8)
	data := 30 + int(le.Uint16(b[26:])) + int(le.Uint16(b[28:]))
	compressed := len(b) - data
	clear(b[14:18])
	if wide {
		clear(b[data-16 : data])
	} else {
		clear(b[18:26])
	}
	if signed {
		b = append(b, "PK\x07\x08"...)
	}
	b = le.AppendUint32(b, crc32.ChecksumIEEE(raw))
	if wide {
		return le.AppendUint64(le.AppendUint64(b, uint64(compressed)), uint64(len(raw)))
	}
	return le.AppendUint32(le.AppendUint32(b, uint32(compressed)), uint32(len(raw)))
}

func TestZIPStreaming(t *testing.T) {
	raw := bytes.Repeat([]byte("streamed payload\x00"), 2500)
	for _, wide := range []bool{false, true} {
		for _, signed := range []bool{false, true} {
			b := streamed(raw, wide, signed)
			const start = 13
			image := append(append(make([]byte, start), b...), b...)
			q := c.Request{MaxRecord: int64(len(b)), MaxExpanded: int64(len(raw))}
			check := func(view content.View, want bool) {
				t.Helper()
				m, e := bin.ZIPEntry(t.Context(), view, start, nil, q)
				if e != nil || len(m) > 1 {
					t.Fatal(e, m)
				}
				got := len(m) == 1 && m[0].Bounded()
				if got != want || got && (m[0].Result != "passed" || m[0].End != start+int64(len(b))) {
					t.Fatal(wide, signed, want, m)
				}
			}
			check(testView(image, start, 0), true)
			for n := len(b) - 1; n > len(b)-27; n-- {
				q.MaxRecord = int64(n)
				check(testView(image, start, 0), false)
			}
			q.MaxRecord = int64(len(image) - start)
			check(testView(image, start, 0), true)
			q.MaxExpanded--
			check(testView(image, start, 0), false)
			q.MaxExpanded++
			for _, pos := range []int{start + 53, start + len(b) - 1, start + len(b), start + len(b) + 1} {
				view, err := content.NewSource(bytes.NewReader(image), "disk", c.ViewDescriptor{ID: "disk", Read: c.Span{Offset: start, Length: q.MaxRecord}}, []c.Span{{Offset: int64(pos), Length: 1}}, 17, 0)
				if err != nil {
					t.Fatal(err)
				}
				check(view, pos >= start+len(b))
			}
			q.MaxRecord = int64(len(b))
			if _, e := bin.ZIPEntry(t.Context(), testView(image, start, 57), start, nil, q); !errors.Is(e, c.ErrBudget) {
				t.Fatal(e)
			}
		}
	}
	// archive/zip's sequential writer uses signed descriptors. The second
	// entry is DEFLATE, the third entry starts at the expected exact end.
	a := stdZIP(3)
	hit := bytes.Index(a[1:], []byte(bin.ZIPLocal)) + 1
	next := hit + 1 + bytes.Index(a[hit+1:], []byte(bin.ZIPLocal))
	m, e := bin.ZIPEntry(t.Context(), testView(a, 0, 0), int64(hit), nil, c.Request{MaxRecord: int64(len(a)), MaxExpanded: 8})
	if e != nil || len(m) != 1 || m[0].End != int64(next) || m[0].Result != "passed" {
		t.Fatal(e, m)
	}
}

func FuzzZIPEntry(t *testing.F) {
	for _, method := range []uint16{0, 8} {
		for _, wide := range []bool{false, true} {
			t.Add(localRecord([]byte("a sample local record"), method, wide))
		}
	}
	t.Add(stdZIP(3))
	for _, wide := range []bool{false, true} {
		for _, signed := range []bool{false, true} {
			t.Add(streamed([]byte("test"), wide, signed))
		}
	}
	t.Fuzz(func(t *testing.T, b []byte) {
		if len(b) < 4 || len(b) > 1<<16 {
			return
		}
		matches, e := bin.ZIPEntry(t.Context(), testView(b, 0, 1<<18), 0, nil, c.Request{MaxRecord: 1 << 16, MaxExpanded: 1 << 16})
		if e != nil && !errors.Is(e, c.ErrBudget) {
			t.Fatal(e)
		}
		for _, m := range matches {
			if m.End < 30 || m.End > int64(len(b)) || m.Bounded() && m.Result != "passed" || m.Back != 0 || m.Anchor != 0 {
				t.Fatal(m)
			}
		}
	})
}
