package ntfs

import (
	"context"
	"strings"
	"testing"
)

func TestRootIndexBindings(t *testing.T) {
	var m rootBindings
	var seen rootVisits
	for number, label := range rootLabels {
		id := ref{uint64(number), uint16(number + 1)}
		b := make([]byte, 66+2*len(label))
		b[0], b[6], b[64], b[65] = 5, 6, byte(len(label)), 3
		for i := range len(label) {
			b[66+i*2] = label[i]
		}
		rec := record{number: id.index, flags: 1, seq: id.seq, attrs: []attribute{{kind: filename, bytes: b}}}
		if number == 5 || number == 11 {
			rec.flags |= 2
		}
		if !reservedRootLabel(strings.ToLower(label)) {
			t.Fatal(number)
		}
		var invalid rootBindings
		for pos, mask := range map[int]byte{0: 1, 6: 6, 64: 1, 65: 3, 66: 1} {
			b[pos] ^= mask
			invalid.observe(rec)
			if invalid[number].id.seq != 0 {
				t.Fatal(number, pos)
			}
			b[pos] ^= mask
		}
		for _, a := range []attribute{rec.attrs[0], {kind: attrList}} {
			copy := rec
			copy.attrs = append(copy.attrs, a)
			invalid.observe(copy)
			if invalid[number].id.seq != 0 {
				t.Fatal(number, a.kind)
			}
		}
		m.observe(rec)
		wrong := ref{id.index, id.seq + 1}
		if seen.complete() || seen.add(&m, wrong) || !seen.add(&m, id) || seen.add(&m, id) {
			t.Fatal(number)
		}
	}
	if !seen.complete() || seen.add(&m, ref{23, 3}) || !reservedRootLabel("..") || reservedRootLabel("$MFT-copy") {
		t.Fatal(seen)
	}
	d := disk{}
	if d.confirmRoot(context.Background(), ref{5, 6}) == nil {
		t.Fatal("missing bindings")
	}
}

func TestRootIndexPreserveAliases(t *testing.T) {
	var idx indexNames
	key := directoryKey{id: ref{48, 3}, label: name{raw: "aa"}}
	for range 127 {
		idx.remember([]directoryKey{key})
	}
	if !idx.fitsRoot([]directoryKey{key}) || idx.fitsRoot([]directoryKey{key, key}) {
		t.Fatal("alias budget")
	}
	if len(idx.byID[key.id]) != 127 || idx.limited || idx.skipped != 0 {
		t.Fatal("destroyed prior hints")
	}
	idx.bytes = (8 << 20) - 1
	if idx.fitsRoot([]directoryKey{key}) {
		t.Fatal("byte budget")
	}
	idx.bytes, idx.count = 0, 65536
	if idx.fitsRoot([]directoryKey{key}) {
		t.Fatal("key budget")
	}
}
