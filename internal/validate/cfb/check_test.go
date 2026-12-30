package cfb

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

func miniDoc() []byte {
	b := make([]byte, 5*512)
	copy(b, Magic)
	put := func(pos int, n uint32) { le.PutUint32(b[pos:], n) }
	for i, n := range map[int]uint16{24: 62, 26: 3, 28: 0xfffe, 30: 9, 32: 6} {
		le.PutUint16(b[i:], n)
	}
	for i, n := range map[int]uint32{44: 1, 48: 1, 56: 4096, 60: 2, 64: 1, 68: end, 76: 0} {
		put(i, n)
	}
	for i := 80; i < 1024; i += 4 {
		put(i, free)
	}
	put(512, fatSector)
	for i := 516; i < 528; i += 4 {
		put(i, end)
	}
	for i, name := range []string{"Root Entry", "Word"} {
		j := 1024 + i*128
		for k, u := range name {
			b[j+2*k] = byte(u)
		}
		b[j+64] = byte(2*len(name) + 2)
		b[j+66] = []byte{root, stream}[i]
		b[j+67] = 1
		put(j+68, free)
		put(j+72, free)
		put(j+76, []uint32{1, free}[i])
		put(j+116, []uint32{3, 0}[i])
		put(j+120, []uint32{64, 8}[i])
	}
	put(1536, end)
	for i := 1540; i < 2048; i += 4 {
		put(i, free)
	}
	copy(b[2048:], "12345678")
	return b
}

func source(b []byte, budget int64) content.View {
	v, err := content.NewSource(bytes.NewReader(b), "d", c.ViewDescriptor{ID: "d", Read: c.Span{Length: int64(len(b))}}, nil, 11, budget)
	if err != nil {
		panic(err)
	}
	return v
}

func TestCFBLimits(t *testing.T) {
	b := miniDoc()
	n := int64(len(b))
	data := append(bytes.Clone(b), b...)
	q := c.Request{MaxRecord: 2 * n}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := Check(ctx, source(data, 0), 0, nil, q); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	for _, budget := range []int64{1, 75, 76, 512, 1024, 1536, 2047} {
		if _, e := Check(t.Context(), source(data, budget), 0, nil, q); !errors.Is(e, c.ErrBudget) {
			t.Fatal(budget, e)
		}
	}
	for _, at := range []int64{0, n} {
		m, e := Check(t.Context(), source(data, 2048), at, nil, q)
		if e != nil || len(m) != 1 || m[0].End != at+n || m[0].Result != "structured" {
			t.Fatal(at, m, e)
		}
	}
	for _, at := range []int64{-1, n * 2} {
		if _, e := Check(t.Context(), source(data, 0), at, nil, q); !errors.Is(e, c.ErrRange) {
			t.Fatal(at, e)
		}
	}
	for i := int64(1); i < n; i++ {
		m, e := Check(t.Context(), source(data, 0), n, nil, c.Request{MaxRecord: i})
		if e != nil || len(m) > 1 || len(m) == 1 && (m[0].Result != "unbounded" || m[0].End != n+76 || m[0].End > n+i) {
			t.Fatal(i, m, e)
		}
	}
}

func TestCFBMetadata(t *testing.T) {
	b := miniDoc()
	for _, pair := range [][2]uint32{
		{0, 42}, {8, 1}, {28, 42}, {32, 7}, {36, 1}, {40, 1}, {44, 0}, {44, free}, {48, 0}, {56, 512},
		{60, 0}, {64, 0}, {64, free}, {68, 0}, {72, free}, {76, 2}, {80, 0},
		{512, end}, {516, 1}, {520, 1}, {524, 2}, {528, end},
		{1024, 0}, {1092, 1}, {1100, 0}, {1124, 7}, {1140, 0}, {1144, 68}, {1144, 128},
		{1152, 0}, {1152, 0xd800}, {1152, 0xdc00}, {1152, '!'}, {1152, '/'}, {1152, ':'}, {1152, '\\'},
		{1216, 0}, {1220, 0}, {1224, 1}, {1228, 0}, {1232, 1}, {1252, 1}, {1260, 1}, {1268, 1},
		{1272, 0}, {1272, 65}, {1276, free}, {1536, 0}, {1540, end},
	} {
		corrupted := bytes.Clone(b)
		le.PutUint32(corrupted[pair[0]:], pair[1])
		m, e := Check(t.Context(), source(corrupted, 0), 0, nil, c.Request{MaxRecord: int64(len(b))})
		if e != nil || len(m) > 1 || len(m) == 1 && m[0].Result != "unbounded" {
			t.Errorf("offset %v: %+v %v", pair, m, e)
		}
	}
	for _, pair := range [][2]uint16{{64, 2}, {64, 7}, {64, 66}, {66, stream}, {67, 2}, {192, 0}, {192, 11}, {194, root}, {194, stream}, {195, 0}} {
		copyOf := bytes.Clone(b)
		le.PutUint16(copyOf[1024+pair[0]:], pair[1])
		m, e := Check(t.Context(), source(copyOf, 0), 0, nil, c.Request{MaxRecord: int64(len(b))})
		if e != nil || len(m) != 1 || m[0].Result != "unbounded" {
			t.Errorf("offset %v: %+v %v", pair, m, e)
		}
	}
}

func TestCFBNames(t *testing.T) {
	for _, tc := range []struct{ raw, out []uint16 }{
		{[]uint16{'a', 0}, []uint16{'A'}},
		{[]uint16{0xd840, 0xdc10, 0}, []uint16{0xd840, 0xdc10}},
		{[]uint16{'a', 0, 0}, nil},
		{[]uint16{0xd840, 'a', 0}, nil},
		{[]uint16{0xd840, 0}, nil},
		{[]uint16{0xdc10, 0}, nil},
	} {
		b := make([]byte, 64)
		for k, n := range tc.raw {
			le.PutUint16(b[k*2:], n)
		}
		key, e := dirKey(b, 2*len(tc.raw))
		if (e == nil) != (tc.out != nil) || compare(key, tc.out) != 0 {
			t.Fatal(tc, key, e)
		}
	}
	if compare([]uint16{'Z'}, []uint16{'A', 'A'}) >= 0 {
		t.Fatal("length order")
	}
}

func FuzzCFB(f *testing.F) {
	b := miniDoc()
	f.Add(uint16(0), []byte(Magic))
	f.Add(uint16(44), []byte{0xff, 0xff, 0xff, 0xff})
	f.Add(uint16(1536), []byte{0, 0, 0, 0})
	f.Add(uint16(1024+76), []byte{2})
	f.Fuzz(func(t *testing.T, pos uint16, patch []byte) {
		data := bytes.Clone(b)
		copy(data[int(pos)%len(data):], patch)
		m, e := Check(t.Context(), source(data, 0), 0, nil, c.Request{MaxRecord: int64(len(data))})
		if e != nil || len(m) > 1 {
			t.Fatal(m, e)
		}
		if len(m) > 0 {
			a := m[0]
			if a.End < 76 || a.End > int64(len(data)) || a.Result != "structured" && a.Result != "unbounded" ||
				a.Result == "structured" && a.End%512 != 0 || a.Result == "unbounded" && a.End != 76 {
				t.Fatal(a)
			}
		}
	})
}
