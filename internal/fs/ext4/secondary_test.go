package ext4

import (
	"bytes"
	"context"
	"errors"
	"math"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestSecondarySlotRules(t *testing.T) {
	var g geometry
	g.groups = 65536
	sb := make([]byte, 1024)
	expected := map[int64]bool{}
	for _, base := range []int64{3, 5, 7} {
		for n := int64(1); n < g.groups; n *= base {
			expected[n] = true
		}
	}
	for _, mode := range []string{"all", "sparse", "pair"} {
		clear(sb)
		if mode != "all" {
			le.PutUint32(sb[100:], 1)
		}
		if mode == "pair" {
			le.PutUint32(sb[92:], 0x200)
			le.PutUint32(sb[0x24c:], 6)
			le.PutUint32(sb[0x250:], 65535)
		}
		for i := int64(-1); i <= g.groups; i++ {
			want := i > 0 && i < g.groups
			if mode == "pair" {
				want = i == 6 || i == 65535
			}
			if mode == "sparse" {
				want = expected[i]
			}
			if backupGroup(i, g, sb) != want {
				t.Fatal(mode, i, want)
			}
		}
	}
}

func TestSecondaryChecksAndStableFields(t *testing.T) {
	b := make([]byte, 1024)
	le.PutUint16(b[56:], 0xef53)
	le.PutUint32(b[100:], 0x400)
	b[0x175] = 1
	le.PutUint32(b[1020:], rawCRC(math.MaxUint32, b[:1020]))
	if !checkedSuper(b) {
		t.Fatal("fixture")
	}
	for n := 0; n < len(b); n++ {
		if checkedSuper(b[:n]) {
			t.Fatal("short", n)
		}
		if _, p, e := decodeSuper(b[:n], 4096); e != nil || p.Matched {
			t.Fatal("short", n, p, e)
		}
		x := bytes.Clone(b)
		x[n] ^= 1
		if checkedSuper(x) {
			t.Fatal("damaged", n)
		}
	}
	for _, pos := range []int{0, 4, 20, 24, 32, 40, 88, 92, 96, 100, 104, 208, 224, 254, 336, 373, 0x24c, 0x250, 0x270, 0x280} {
		x := bytes.Clone(b)
		x[pos] ^= 1
		if bytes.Equal(fixedGeometry(b), fixedGeometry(x)) {
			t.Fatal("ignored layout", pos)
		}
	}
	for _, pos := range []int{12, 16, 44, 48, 52, 58, 90, 136, 376, 1020} {
		x := bytes.Clone(b)
		x[pos] ^= 1
		if !bytes.Equal(fixedGeometry(b), fixedGeometry(x)) {
			t.Fatal("mutable included", pos)
		}
	}
	v, e := f.ReaderView("input", "v1", bytes.NewReader(b), 1024, nil)
	if e != nil {
		t.Fatal(e)
	}
	if _, p, e := secondaryGeometry(t.Context(), f.Member{Size: 1024, View: v}); e != nil || p.Matched {
		t.Fatal(p, e)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	fd, e := f.ReaderView("input", "v1", bytes.NewReader(make([]byte, 4096)), 4096, nil)
	if e != nil {
		t.Fatal(e)
	}
	if _, _, e = secondaryGeometry(ctx, f.Member{Size: 4096, View: fd}); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
