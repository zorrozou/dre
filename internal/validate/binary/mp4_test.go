package binary_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
	bin "github.com/zorrozou/dre/internal/validate/binary"
)

func mpWords(v ...uint32) []byte {
	var p []byte
	for _, n := range v {
		p = binary.BigEndian.AppendUint32(p, n)
	}
	return p
}

func mpAtom(tag string, p ...[]byte) []byte {
	body := bytes.Join(p, nil)
	h := append(mpWords(uint32(8+len(body))), tag...)
	return append(h, body...)
}

func mpTime(tag string, n int) []byte {
	data := make([]byte, n)
	binary.BigEndian.PutUint32(data[12:], 1)
	return mpAtom(tag, data)
}

// A single four-byte chunk and its movie. Packet bytes are opaque.
func mpClip(frag bool, offset uint32) []byte {
	f := mpAtom("ftyp", []byte("isom"), mpWords(0))
	media := mpAtom("mdat", mpWords(99))
	dref := mpAtom("dref", mpWords(0, 1), mpAtom("url ", mpWords(1)))
	desc := mpAtom("stsd", mpWords(0, 1), mpAtom("sowt", mpWords(0, 1)))
	st := mpAtom("stbl", desc, mpAtom("stts", mpWords(0, 1, 1, 1)), mpAtom("stsc", mpWords(0, 1, 1, 1, 1)),
		mpAtom("stsz", mpWords(0, 4, 1)), mpAtom("stco", mpWords(0, 1, offset)))
	var ext []byte
	if frag {
		st = mpAtom("stbl", desc, mpAtom("stts", mpWords(0, 0)), mpAtom("stsc", mpWords(0, 0)),
			mpAtom("stsz", mpWords(0, 0, 0)), mpAtom("stco", mpWords(0, 0)))
		ext = mpAtom("mvex", mpAtom("trex", mpWords(0, 1, 1, 1, 4, 0)))
	}
	minf := mpAtom("minf", mpAtom("dinf", dref), st)
	md := mpAtom("mdia", mpTime("mdhd", 24), mpAtom("hdlr", mpWords(0, 0), []byte("soun"), make([]byte, 12)), minf)
	movie := mpAtom("moov", mpTime("mvhd", 100), mpAtom("trak", mpTime("tkhd", 84), md), ext)
	if !frag {
		return bytes.Join([][]byte{f, media, movie}, nil)
	}
	fragment := func(d uint32) []byte {
		return mpAtom("moof", mpAtom("mfhd", mpWords(0, 1)),
			mpAtom("traf", mpAtom("tfhd", mpWords(0x20000, 1)), mpAtom("trun", mpWords(1, 1, d))))
	}
	moof := fragment(uint32(len(fragment(0))) + offset)
	return bytes.Join([][]byte{f, movie, moof, media}, nil)
}

func TestMP4(t *testing.T) {
	for _, fragmented := range []bool{false, true} {
		start := uint32(24)
		if fragmented {
			start = 8
		}
		frame := mpClip(fragmented, start)
		offset := int64(11)
		data := append(make([]byte, offset), frame...)
		view := archiveView(t, data, 1<<24)
		for n := 1; n <= len(frame); n++ {
			q := c.Request{MaxRecord: int64(n)}
			m, e := bin.MP4(t.Context(), view, offset, nil, q)
			if e != nil || len(m) > 1 || len(m) > 0 && m[0].End > offset+int64(n) {
				t.Fatal(n, m, e)
			}
			if n < len(frame) {
				if len(m) > 0 && m[0].Bounded() {
					t.Fatal(n, m)
				}
			} else if len(m) != 1 || m[0].End != offset+int64(n) || m[0].Result != "structured" || m[0].Anchor != 4 {
				t.Fatal(m)
			}
		}
		q := c.Request{MaxRecord: 1 << 20}
		for _, at := range []uint32{0, start - 1, start + 1, 0xffffffff} {
			raw := mpClip(fragmented, at)
			m, e := bin.MP4(t.Context(), archiveView(t, raw, 1<<22), 0, nil, q)
			if e != nil || len(m) != 1 || m[0].Bounded() {
				t.Fatal(at, m, e)
			}
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, e := bin.MP4(ctx, view, offset, nil, q); !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
		for _, n := range []int64{2, 16, 45, 120} {
			if _, e := bin.MP4(t.Context(), archiveView(t, data, n), offset, nil, q); !errors.Is(e, c.ErrBudget) {
				t.Fatal(n, e)
			}
		}
	}
}

func FuzzMP4(f *testing.F) {
	f.Add(mpClip(false, 24), uint16(1024))
	f.Add(mpClip(true, 8), uint16(1024))
	f.Add(mpWords(0, 1, 24), uint16(1024))
	f.Fuzz(func(t *testing.T, b []byte, n uint16) {
		if len(b) == 0 || len(b) > 65536 {
			return
		}
		limit := int64(n) + 1
		choices := [][]byte{b}
		if len(b) <= 64 {
			for _, row := range []struct {
				fragment bool
				off      uint32
				tag      string
			}{{false, 24, "stco"}, {true, 8, "trun"}} {
				base := mpClip(row.fragment, row.off)
				at := bytes.Index(base, []byte(row.tag)) + 4
				copy(base[at:], b)
				choices = append(choices, base)
			}
		}
		for _, raw := range choices {
			m, e := bin.MP4(t.Context(), archiveView(t, raw, 1<<23), 0, nil, c.Request{MaxRecord: limit})
			if e != nil || len(m) > 1 || len(m) == 1 && (m[0].End < 8 || m[0].End > min(int64(len(raw)), limit)) {
				t.Fatal(len(raw), limit, m, e)
			}
		}
	})
}
