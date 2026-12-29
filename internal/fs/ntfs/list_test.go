package ntfs

import (
	"context"
	"errors"
	"reflect"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func rawEntry(kind uint32, slot uint16) []byte {
	b := make([]byte, 32)
	le.PutUint32(b, kind)
	le.PutUint16(b[4:], 32)
	b[7] = 26
	le.PutUint64(b[16:], uint64(9)<<48|42)
	le.PutUint16(b[24:], slot)
	return b
}

func TestResidentList(t *testing.T) {
	// Independently encode three resident attributes inside a protected
	// FILE record. Neither the index itself nor a name creates a stream.
	b := recordBytes()
	offset := 56
	put := func(kind uint32, id uint16, value []byte) {
		n := (24 + len(value) + 7) &^ 7
		s := b[offset : offset+n]
		le.PutUint32(s, kind)
		le.PutUint32(s[4:], uint32(n))
		le.PutUint16(s[14:], id)
		le.PutUint32(s[16:], uint32(len(value)))
		le.PutUint16(s[20:], 24)
		copy(s[24:], value)
		offset += n
	}
	put(0x10, 0, make([]byte, 48))
	put(attrList, 3, append(rawEntry(0x10, 0), rawEntry(dataAttr, 1)...))
	put(dataAttr, 1, []byte("original"))
	le.PutUint32(b[offset:], 0xffffffff)
	le.PutUint32(b[24:], uint32(offset+8))
	d := disk{geometry: geometry{recordSize: 1024, sector: 512, cluster: 4096, id: "v"}}
	r, e := parse(b, 42, d.geometry)
	if e != nil {
		t.Fatal(e)
	}
	w, skips, e := d.expand(t.Context(), r)
	if e != nil || skips != (listIssues{}) || len(w.attrs) != 1 || w.attrs[0].carrier.number != 42 || string(w.attrs[0].bytes) != "original" {
		t.Fatal(e, skips)
	}
	r.attrs[1].bytes[32+22]++
	w, skips, e = d.expand(t.Context(), r)
	if e != nil || skips != (listIssues{streams: 1}) || len(w.attrs) != 0 {
		t.Fatal(e, skips)
	}
	r.attrs = append(r.attrs, r.attrs[1])
	if _, _, e = d.expand(t.Context(), r); e == nil {
		t.Fatal("multiple lists")
	}
}

func TestCompressionAcrossContinuations(t *testing.T) {
	d, first := compressionFixture(t, []byte{0x11, 1, 9, 0}, 16, 2)
	d.id = "v"
	le.PutUint64(first.bytes[24:], 0)
	_, second := compressionFixture(t, []byte{0x11, 1, 4, 1, 14, 0}, 16, 2)
	le.PutUint64(second.bytes[16:], 1)
	le.PutUint64(second.bytes[40:], 0)
	r := record{number: 42, seq: 9, attrs: []attribute{first}}
	ext := record{number: 50, seq: 7, base: uint64(9)<<48 | 42, attrs: []attribute{second}}
	l := lookup{d: d, base: &r, cache: map[uint64]carrier{
		42: {record: &r, byInstance: map[uint16]int{0: 0}},
		50: {record: &ext, byInstance: map[uint16]int{0: 0}},
	}}
	entries := []listEntry{{kind: dataAttr, segment: ref{42, 9}}, {kind: dataAttr, segment: ref{50, 7}, start: 1}}
	a, e := l.stream(t.Context(), entries)
	if e != nil {
		t.Fatal(e)
	}
	runs, e := d.fileRuns(t.Context(), r, a)
	if e != nil || len(runs) != 1 || runs[0].State != f.Decoded {
		t.Fatal(runs, e)
	}
	inputs := runs[0].Unit.Inputs
	if len(inputs) != 2 || inputs[0].Physical != 9*4096 || inputs[1].Physical != 4*4096 {
		t.Fatal(inputs)
	}
	second.bytes[74] = 9
	if _, e = l.stream(t.Context(), entries); !errors.Is(e, f.ErrCorrupt) {
		t.Fatal("overlapping physical runs", e)
	}
	second.bytes[74] = 4
	entries[1].segment.seq++
	if _, e = l.stream(t.Context(), entries); !errors.Is(e, f.ErrCorrupt) {
		t.Fatal("wrong generation", e)
	}
	entries[1].segment.seq--
	l.cache[50] = carrier{err: f.ErrGap}
	if _, e = l.stream(t.Context(), entries); !errors.Is(e, f.ErrGap) {
		t.Fatal("partial compression map", e)
	}
}

func TestListFailures(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	a := rawEntry(0x10, 0)
	if _, e := parseList(ctx, a); e != context.Canceled {
		t.Fatal(e)
	}
	for _, b := range [][]byte{a[:25], append(a, a...), append(rawEntry(dataAttr, 1), a...), rawEntry(attrList, 3), make([]byte, 1<<20+1)} {
		if _, e := parseList(t.Context(), b); e == nil {
			t.Fatal("accepted invalid list")
		}
	}
}

func FuzzAttributeList(fz *testing.F) {
	fz.Add(append(rawEntry(0x10, 0), rawEntry(dataAttr, 1)...))
	named := rawEntry(dataAttr, 2)
	named[6], named[26] = 1, 'z'
	fz.Add(named)
	fz.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > 8192 {
			return
		}
		entries, e := parseList(t.Context(), raw)
		again, err := parseList(t.Context(), raw)
		if !reflect.DeepEqual(entries, again) || e != err {
			t.Fatal("nondeterministic")
		}
		if e != nil {
			if entries != nil {
				t.Fatal("partial list")
			}
			return
		}
		if len(entries) < 1 || len(entries) > len(raw)/32 {
			t.Fatal(len(entries))
		}
		seen := map[string]bool{}
		for _, x := range entries {
			if seen[x.location()] || x.kind == 0 || x.kind == attrList {
				t.Fatal(x)
			}
			seen[x.location()] = true
		}
	})
}
