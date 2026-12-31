package xfs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"hash/crc32"
	"slices"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func sealSpaceV5(b []byte, at int) {
	clear(b[at : at+4])
	le.PutUint32(b[at:], crc32.Checksum(b, table))
}

// Make three levels with independent key orderings. Only metadata is
// backed by bytes; the described free space has no test payload.
func threeV5Space() ([]byte, []region) {
	raw := make([]byte, 185*1024)
	h := raw[512:1024]
	put := be.PutUint32
	copy(h, "XAGF")
	put(h[4:], 1)
	put(h[12:], 32768)
	put(h[16:], 2)
	put(h[20:], 100)
	put(h[28:], 3)
	put(h[32:], 3)
	var rows []region
	var total uint32
	for i := range 4800 {
		start, n := int64(320+6*i), int64(i%4+1)
		rows = append(rows, region{start, start + n})
		total += uint32(n)
	}
	put(h[52:], total)
	put(h[56:], 4)
	put(h[60:], 164)
	sealSpaceV5(h, 216)
	for kind, base := range []int{2, 100} {
		order := rows
		if kind == 1 {
			order = nil
			for n := int64(1); n <= 4; n++ {
				for _, r := range rows {
					if r.end-r.first == n {
						order = append(order, r)
					}
				}
			}
		}
		page := func(no, level, count, i, n int) []byte {
			b := raw[no*1024 : (no+1)*1024]
			copy(b, []string{"AB3B", "AB3C"}[kind])
			be.PutUint16(b[4:], uint16(level))
			be.PutUint16(b[6:], uint16(count))
			be.PutUint64(b[8:], ^uint64(0))
			if i > 0 {
				put(b[8:], uint32(no-1))
			}
			if i+1 < n {
				put(b[12:], uint32(no+1))
			}
			be.PutUint64(b[16:], uint64(2*no))
			return b
		}
		point := func(parent []byte, i, no int, b []byte) {
			copy(parent[56+8*i:], b[56:64])
			put(parent[56+8*80+4*i:], uint32(no))
			sealSpaceV5(b, 52)
		}
		top := page(base, 2, 2, 0, 1)
		for p := range 2 {
			branch := page(base+1+p, 1, 40, p, 2)
			for j := range 40 {
				k := p*40 + j
				no := base + 3 + k
				leaf := page(no, 0, 60, k, 80)
				for a, r := range order[k*60 : (k+1)*60] {
					put(leaf[56+a*8:], uint32(r.first))
					put(leaf[60+a*8:], uint32(r.end-r.first))
				}
				point(branch, j, no, leaf)
			}
			point(top, p, base+1+p, branch)
		}
		sealSpaceV5(top, 52)
	}
	return raw, rows
}

func testSpaceV5(ctx context.Context, raw []byte, gaps ...f.Span) (ag, error) {
	d := &disk{geometry: geometry{block: 1024, sector: 512, agblocks: 32768, blocks: 98304, ags: 3, logstart: 40000, logblocks: 512, meta: make([]byte, 16)}, groups: make([]ag, 3)}
	v, e := f.ReaderView("input", "trees", bytes.NewReader(raw), d.block*d.blocks, gaps)
	if e != nil {
		return ag{}, e
	}
	d.m.View = v
	e = d.verifiedSpace(ctx, 0)
	return d.groups[0], e
}

func TestV5SpaceIndexThreeLevels(t *testing.T) {
	raw, rows := threeV5Space()
	ctx := t.Context()
	a, e := testSpaceV5(ctx, raw)
	if e != nil || !a.spaceOK || !slices.Equal(a.extents, rows) || len(a.system) != 166 {
		t.Fatal(e, len(a.extents), len(a.system))
	}
	fmt.Println("FC07a.11 model", len(a.extents), len(a.system))
	cases := 0
	refused := func(why string) {
		t.Helper()
		a, e := testSpaceV5(ctx, raw)
		if e == nil || a.spaceOK || len(a.extents) > 0 || len(a.system) > 0 {
			t.Fatal(why, e, len(a.extents), len(a.system))
		}
		cases++
	}
	for _, block := range []int{2, 3, 4, 5, 44, 45, 84, 100, 101, 102, 103, 142, 143, 182} {
		b := raw[block*1024 : (block+1)*1024]
		original := slices.Clone(b)
		for _, p := range []int{0, 5, 6, 9, 14, 21, 32, 51, 52, 56, 64} {
			b[p] ^= 1
			if p != 52 {
				sealSpaceV5(b, 52)
			}
			refused(fmt.Sprint(block, p))
			copy(b, original)
		}
		if u16(b, 4) != 0 {
			be.PutUint32(b[56+8*80:], uint32(block))
			sealSpaceV5(b, 52)
			refused("cycle")
			copy(b, original)
		}
		if a, e := testSpaceV5(ctx, raw, f.Span{Offset: int64(block)*1024 + 55, Length: 1}); !errors.Is(e, f.ErrGap) || a.spaceOK || len(a.extents) > 0 {
			t.Fatal(block, e)
		}
		cases++
	}
	h := raw[512:1024]
	for _, p := range []int{4, 8, 12, 16, 20, 28, 32, 52, 56, 60, 64, 216} {
		h[p] ^= 1
		if p != 216 {
			sealSpaceV5(h, 216)
		}
		refused("header")
		h[p] ^= 1
		sealSpaceV5(h, 216)
	}
	// Exchange the lengths of two interior rows in block order. The
	// number of records, total free bytes and longest run do not change.
	b := raw[5*1024 : 6*1024]
	b[71], b[79] = b[79], b[71]
	sealSpaceV5(b, 52)
	refused("different allocation")
	b[71], b[79] = b[79], b[71]
	sealSpaceV5(b, 52)
	a, e = testSpaceV5(ctx, raw)
	if e != nil || !a.spaceOK || !slices.Equal(rows, a.extents) {
		t.Fatal(e)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, e = testSpaceV5(canceled, raw); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	fmt.Println("FC07a.11 refused", cases)
}

func FuzzV5SpaceIndex(fz *testing.F) {
	raw, _ := threeV5Space()
	// Retain one leaf per tree with no records. A zero-record root is
	// valid when the group is full. Generate small unsorted inputs too.
	sample := make([]byte, 4096)
	copy(sample[:1024], raw[:1024])
	h := sample[512:1024]
	for pos, n := range map[int]uint32{20: 3, 28: 1, 32: 1, 52: 0, 56: 0, 60: 0} {
		be.PutUint32(h[pos:], n)
	}
	sealSpaceV5(h, 216)
	for i := 2; i <= 3; i++ {
		b := sample[i*1024 : (i+1)*1024]
		copy(b, []string{"AB3B", "AB3C"}[i-2])
		be.PutUint64(b[8:], ^uint64(0))
		be.PutUint64(b[16:], uint64(i*2))
		sealSpaceV5(b, 52)
	}
	fz.Add([]byte{})
	fz.Add([]byte{3, 0, 6, 1})
	fz.Add([]byte{1, 0, 12, 255})
	fz.Fuzz(func(t *testing.T, b []byte) {
		if len(b) > 160 {
			return
		}
		x := slices.Clone(sample)
		for len(b) >= 4 {
			at := int(u16(b, 1))
			page, crc := x[512:1024], 216
			if b[0]%3 != 0 {
				n := 1024 * (1 + int(b[0]%3))
				page, crc = x[n:n+1024], 52
			}
			page[at%len(page)] ^= b[3]
			sealSpaceV5(page, crc)
			b = b[4:]
		}
		a, e := testSpaceV5(t.Context(), x)
		if e != nil {
			if a.spaceOK || len(a.extents) != 0 || len(a.system) > 0 {
				t.Fatal("retained prefix")
			}
			return
		}
		if !a.spaceOK || len(a.extents) != int(u16(x, 2048+6)) || len(a.extents) != int(u16(x, 3072+6)) {
			t.Fatal("extent count")
		}
		var ending int64
		for _, r := range a.extents {
			if r.first < ending || r.first < 1 || r.first >= r.end || r.end > 32768 {
				t.Fatal(r)
			}
			ending = r.end
		}
	})
}
