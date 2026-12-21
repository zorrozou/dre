package btrfs

import (
	"bytes"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"testing"
)

func fakeFrame(sector int, sizes ...int) []byte {
	buf := make([]byte, 4)
	for _, n := range sizes {
		buf = le.AppendUint32(buf, uint32(n))
		buf = append(buf, bytes.Repeat([]byte{1}, n)...)
		if left := sector - len(buf)%sector; left < 4 {
			buf = append(buf, make([]byte, left)...)
		}
	}
	le.PutUint32(buf, uint32(len(buf)))
	return buf
}

func TestLZOHeaders(t *testing.T) {
	for _, sector := range []int{4096, 8192, 16384, 32768, 65536} {
		for k := 0; k <= 4; k++ {
			raw := fakeFrame(sector, sector-8-k, 17)
			total := len(raw)
			raw = append(raw, make([]byte, 2*sector-total)...)
			q := int64(sector)
			parts, e := lzoSegments(raw, q, 2*q, 0, false)
			start := q + 4
			if k == 4 {
				start = q
			}
			if e != nil || len(parts) != 2 || parts[0].Offset != 8 || parts[1].Offset != start || parts[1].Length != 17 {
				t.Fatal(sector, k, parts, e)
			}
			if k > 0 && k < 4 {
				raw[sector-1] = 1
				if x, e := lzoSegments(raw, q, 2*q, 0, false); x != nil || e == nil {
					t.Fatal("bad inner padding", sector, k)
				}
				raw[sector-1] = 0
			}
			left, e := lzoSegments(raw, q, 2*q, 1, false)
			if e != nil || len(left) != 0 {
				t.Fatal("unknown first", e, left)
			}
			right, e := lzoSegments(raw, q, 2*q, 2, false)
			if e != nil || len(right) != 1+btoi(k == 4) {
				t.Fatal("unknown second", k, e, right)
			}
			for _, off := range []int{0, 2, 4, 6, int(start) - 4, int(start) - 2, total, total + 1, len(raw) - 1} {
				bad := bytes.Clone(raw)
				bad[off] ^= 0xff
				if x, e := lzoSegments(bad, q, 2*q, 0, false); x != nil || e == nil {
					t.Fatal("invalid header/pad", sector, k, off)
				}
			}
		}
	}
	raw := fakeFrame(4096, 7)
	for _, q := range []struct {
		a, b int64
		g    uint32
		i    bool
	}{
		{4095, 7, 0, true}, {65537, 7, 0, true}, {4096, 0, 0, true}, {4096, 4097, 0, true}, {4096, 7, 1, true},
		{4096, 7, 0, false}, {4096, 4096, 0, false}, {4096, 131073, 0, true},
	} {
		if x, e := lzoSegments(raw, q.a, q.b, q.g, q.i); x != nil || e == nil {
			t.Fatal(q)
		}
	}
	for _, bad := range [][]byte{nil, raw[:12], raw[:13], append(bytes.Clone(raw), 0), fakeFrame(4096, 7, 8), fakeFrame(4096, 4096)} {
		if x, e := lzoSegments(bad, 4096, 7, 0, true); x != nil || e == nil {
			t.Fatal(len(bad))
		}
	}
	for _, n := range []int{1, 2, 3, 4, 4422} {
		raw := fakeFrame(4096, n, 9)
		raw = append(raw, make([]byte, (4096-len(raw)%4096)%4096)...)
		if x, e := lzoSegments(raw, 4096, 8192, 0, false); x != nil || e == nil {
			t.Fatal(n, x)
		}
	}
}

func btoi(v bool) int {
	if v {
		return 1
	}
	return 0
}

func TestLZOInline(t *testing.T) {
	raw := make([]byte, 21)
	le.PutUint64(raw[8:], 3)
	raw[16] = 2
	raw = append(raw, 15, 0, 0, 0, 7, 0, 0, 0, 18, 'x', 0, 0, 17, 0, 0)
	for _, tc := range []struct {
		features uint64
		mutate   int
		ok       bool
	}{
		{lzoFeature, -1, true}, {0, -1, false}, {lzoFeature, 17, false}, {lzoFeature, 18, false}, {lzoFeature, 21, false}, {lzoFeature, 25, false},
	} {
		v := bytes.Clone(raw)
		if tc.mutate >= 0 {
			v[tc.mutate] ^= 1
		}
		x := extent{0, item{raw: v, member: "disk", physical: 1024}}
		m := mapper{d: &disk{format: format{features: tc.features, sector: 4096}}, file: file{n: &inode{size: 3, extents: []extent{x}}}}
		n, e := m.mapExtent(t.Context(), x)
		if e != nil || n != 3 || len(m.runs) != 1 {
			t.Fatal(tc, n, e, m.runs)
		}
		r := m.runs[0]
		if !tc.ok {
			if r.State != f.Missing || r.Unit != nil {
				t.Fatal(tc, r)
			}
			continue
		}
		if r.State != f.Decoded || r.Unit == nil || r.Unit.Codec != "lzo1x" || len(r.Unit.Inputs) != 1 || r.Unit.Inputs[0].Physical != 1053 || r.Unit.Inputs[0].Length != 7 || !r.Unit.ZeroTail {
			t.Fatal(tc, r)
		}
	}
}

func FuzzLZOFrame(fz *testing.F) {
	fz.Add(fakeFrame(4096, 100), uint8(0), uint8(0), uint32(0), true)
	raw := fakeFrame(4096, 4087, 45)
	fz.Add(append(raw, make([]byte, 8192-len(raw))...), uint8(0), uint8(1), uint32(0), false)
	fz.Fuzz(func(t *testing.T, b []byte, shift, n uint8, gaps uint32, inline bool) {
		q := int64(4096) << (shift % 5)
		ram := q * int64(n%32+1)
		spans, e := lzoSegments(b, q, ram, gaps, inline)
		if e != nil && len(spans) != 0 || e == nil && gaps == 0 && int64(len(spans))*q != ram {
			t.Fatal(q, ram, e, spans)
		}
		end := int64(4)
		for _, p := range spans {
			if p.Offset < end+4 || p.Offset-end > 7 || p.End() > int64(len(b)) || p.Length < 5 || p.Offset%q > 0 && p.Offset%q < 4 {
				t.Fatal(p, end)
			}
			end = p.End()
		}
	})
}
