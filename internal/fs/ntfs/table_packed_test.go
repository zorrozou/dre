package ntfs

import (
	"errors"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func validPair() (tablePair, []attribute) {
	seg := ref{index: 40, seq: 7}
	p := tablePair{
		data:   listEntry{kind: dataAttr, segment: seg, start: 8},
		bitmap: listEntry{kind: bitmapAttr, segment: seg, instance: 1},
	}
	attr := []attribute{
		{kind: dataAttr, bytes: make([]byte, 72), nonresident: true},
		{kind: bitmapAttr, bytes: make([]byte, 72), nonresident: true, instance: 1},
	}
	le.PutUint64(attr[0].bytes[16:], 8)
	return p, attr
}

func TestTablePairOnce(t *testing.T) {
	p, attrs := validPair()
	var single *tablePair
	for _, as := range [][]attribute{nil, attrs} {
		if _, err := single.accept(p.data, as); !errors.Is(err, f.ErrCorrupt) {
			t.Fatal(err)
		}
	}
	if a, err := single.accept(p.data, attrs[:1]); err != nil || a.kind != dataAttr {
		t.Fatal(err)
	}
	if _, err := p.accept(p.bitmap, attrs); !errors.Is(err, f.ErrCorrupt) || p.saved.kind != 0 {
		t.Fatal(err)
	}
	got, err := p.accept(p.data, attrs)
	if err != nil || got.kind != dataAttr || p.saved.kind != bitmapAttr {
		t.Fatal(err)
	}
	if _, err = p.accept(p.data, attrs); !errors.Is(err, f.ErrCorrupt) {
		t.Fatal(err)
	}
	d := &disk{geometry: geometry{recordSize: 1024, cluster: 4096}}
	runs := []f.Run{{Span: f.Span{Offset: 0, Length: 80 * 1024}}}
	a, err := d.tableAttribute(t.Context(), record{}, p.bitmap, runs, 80, &p)
	if err != nil || a.kind != bitmapAttr || a.instance != 1 {
		t.Fatal(err)
	}
	for i, bad := range []listEntry{{}, p.bitmap, p.bitmap} {
		if i == 1 {
			bad.segment.seq++
		}
		if i == 2 {
			bad.instance++
		}
		if _, err = d.tableAttribute(t.Context(), record{}, bad, runs, 80, &p); !errors.Is(err, f.ErrCorrupt) {
			t.Fatal(err)
		}
	}
	p.saved = attribute{}
	if _, err = d.tableAttribute(t.Context(), record{}, p.bitmap, runs, 80, &p); !errors.Is(err, f.ErrCorrupt) {
		t.Fatal(err)
	}
}

func FuzzTablePair(t *testing.F) {
	for i := byte(0); i <= 19; i++ {
		t.Add(i, byte(1), uint16(1))
	}
	t.Fuzz(func(t *testing.T, variant, slot byte, delta uint16) {
		p, attrs := validPair()
		a := &attrs[slot&1]
		b := delta | 1
		entry := p.data
		op := variant % 20
		switch op {
		case 0:
		case 1:
			attrs = nil
		case 2:
			attrs = attrs[:1]
		case 3:
			attrs = append(attrs, *a)
		case 4:
			attrs[0], attrs[1] = attrs[1], attrs[0]
		case 5:
			a.kind ^= uint32(b)
		case 6:
			a.name = "named"
		case 7:
			a.nonresident = false
		case 8:
			a.flags = b
		case 9:
			a.instance ^= b
		case 10:
			a.bytes = a.bytes[:delta%64]
		case 11:
			a.bytes[16+delta%8] ^= byte(b)
		case 12:
			a.bytes[34+delta%2] ^= byte(b)
		case 13:
			p.bitmap.instance = 0
			attrs[1].instance = 0
		case 14:
			p.bitmap.segment.seq ^= b
		case 15:
			p.bitmap.segment.index ^= uint64(b)
		case 16:
			entry.instance ^= b
		case 17:
			p.bitmap.kind = dataAttr
			attrs[1].kind = dataAttr
		case 18:
			p.bitmap.name = "alternate"
		case 19:
			p.data.name = "alternate"
			entry = p.data
		}
		got, err := p.accept(entry, attrs)
		if op == 0 {
			if err != nil || got.kind != dataAttr || p.saved.kind != bitmapAttr || p.saved.instance != 1 {
				t.Fatal(err)
			}
		} else if !errors.Is(err, f.ErrCorrupt) || p.saved.kind != 0 || got.kind != 0 {
			t.Fatal(op, err)
		}
	})
}
