package f2fs

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestSerialOrder(t *testing.T) {
	for _, pair := range [][2]uint64{{9, 10}, {math.MaxUint64, 0}, {math.MaxUint64 - 7, 20}, {0, 1<<63 - 1}} {
		a, b := &checkpoint{version: pair[0]}, &checkpoint{version: pair[1]}
		if order, err := ranks(a, b); err != nil || order != [2]uint64{1, 2} {
			t.Fatal(order, err)
		}
		if order, err := ranks(b, a); err != nil || order != [2]uint64{2, 1} {
			t.Fatal(order, err)
		}
		if order, err := ranks(a, a); err != nil || order != [2]uint64{1, 1} {
			t.Fatal(order, err)
		}
		if order, err := ranks(nil, b); err != nil || order != [2]uint64{1, 1} {
			t.Fatal(order, err)
		}
		b.version = a.version + 1<<63
		if _, err := ranks(a, b); !errors.Is(err, f.ErrCorrupt) {
			t.Fatal(err)
		}
	}
}

func summaryTestInput(pages int) (*checkpoint, [][]byte) {
	c := &checkpoint{disk: &disk{geometry: geometry{segments: 12}}, active: map[uint32][]byte{}, header: make([]byte, 4096)}
	raw := make([][]byte, pages+3)
	for i := range raw {
		raw[i] = make([]byte, 4096)
	}
	for i := 0; i < 3; i++ {
		le.PutUint32(c.header[84+4*i:], uint32(i))
		le.PutUint32(c.header[36+4*i:], uint32(i+6))
		raw[pages+i][4091] = 1
	}
	return c, raw
}

func TestSummaryPages(t *testing.T) {
	// Independent fixed offsets. 439 entries fit after two 507 byte
	// journals. Each continuation page has room for 584 more.
	for _, n := range []int{0, 438, 439, 440, 1023, 1024, 1536} {
		pages := 1
		if n > 439 {
			pages++
		}
		if n > 1023 {
			pages++
		}
		c, raw := summaryTestInput(pages)
		raw[0][1], raw[0][508] = 1, 2
		for i := 0; i < 3; i++ {
			count := min(max(n-i*512, 0), 512)
			if count == 512 {
				c.header[176+i] = 1
			} else {
				le.PutUint16(c.header[116+2*i:], uint16(count))
			}
		}
		for i := range n {
			off, page := 1014+7*i, 0
			if i >= 439 {
				off, page = ((i-439)%584)*7, 1+(i-439)/584
			}
			le.PutUint32(raw[page][off:], uint32(i+7))
		}
		a, b, e := c.summaries(raw, true)
		if e != nil || a[1] != 1 || b[1] != 2 || len(c.active) != 6 {
			t.Fatal(n, e)
		}
		for i := range 3 * 512 {
			want := 0
			if i < n {
				want = i + 7
			}
			if u32(c.active[uint32(i/512)], (i%512)*7) != uint32(want) {
				t.Fatal(n, i)
			}
		}
	}
	c, raw := summaryTestInput(3)
	raw[0][3584], raw[2][3584] = 4, 5
	raw[1][511*7] = 19
	if a, b, e := c.summaries(raw, false); e != nil || a[0] != 4 || b[0] != 5 || c.active[1][511*7] != 19 {
		t.Fatal(e)
	}
	for i := range 5 {
		c, raw := summaryTestInput(1)
		switch i {
		case 0:
			le.PutUint16(c.header[116:], 440)
		case 1:
			le.PutUint16(c.header[116:], 513)
		case 2:
			c.header[176] = 2
		case 3:
			raw[2][4091] = 0
		case 4:
			le.PutUint32(c.header[36:], 2)
		}
		if _, _, e := c.summaries(raw, true); !errors.Is(e, f.ErrCorrupt) {
			t.Fatal(i, e)
		}
	}
}

func directorySample() []byte {
	p := make([]byte, 4096)
	p[0] = 3
	// 214 slots. Name uses two adjacent slots.
	le.PutUint32(p[34:], 7)
	le.PutUint16(p[38:], 9)
	p[40] = 1
	copy(p[2384:], "123456789")
	return p
}
func TestNames(t *testing.T) {
	p := directorySample()
	out, e := appendDirectory(nil, p)
	if e != nil || len(out) != 1 || out[0] != (child{7, 1, "123456789"}) {
		t.Fatal(out, e)
	}
	for _, mod := range [][2]int{{0, 1}, {38, 0}, {2384, 0}, {2385, '/'}, {40, 8}, {34, 2}} {
		p := directorySample()
		p[mod[0]] = byte(mod[1])
		if _, e := appendDirectory(nil, p); !errors.Is(e, f.ErrCorrupt) {
			t.Fatal(mod, e)
		}
	}
}
func TestNodeGaps(t *testing.T) {
	b := make([]byte, 4096)
	le.PutUint64(b[24:], 5)
	le.PutUint32(b[4052:], 11)
	x := inode{page: page{id: 3, b: b}, size: 4096 * 924, start: 360, limit: 4052}
	c := &checkpoint{disk: &disk{geometry: geometry{ssa: 2}}, nodes: map[uint32]nodeRef{11: {ino: 34}}}
	rr, e := c.runs(t.Context(), x)
	if e != nil || len(rr) != 2 || rr[0].State != f.Missing || rr[1].State != f.Missing {
		t.Fatal(rr, e)
	}
	le.PutUint64(b[24:], 1)
	if _, e := c.runs(t.Context(), x); !errors.Is(e, f.ErrCorrupt) {
		t.Fatal(e)
	}
	le.PutUint32(b[4052:], 3)
	if _, e := c.runs(t.Context(), x); !errors.Is(e, f.ErrCorrupt) {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := c.runs(ctx, x); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
func FuzzDirectory(fz *testing.F) {
	fz.Add(directorySample())
	fz.Add([]byte{1, 2, 3})
	fz.Add(make([]byte, 3536))
	fz.Fuzz(func(t *testing.T, b []byte) {
		a, e := appendDirectory(nil, b)
		if e != nil {
			return
		}
		var n int
		for _, x := range a {
			n += (len(x.name) + 7) / 8
			if x.id < 3 || x.kind < 1 || x.kind > 7 || len(x.name) < 1 || len(x.name) > 255 || strings.ContainsAny(x.name, "/\x00") {
				t.Fatal(x)
			}
		}
		if n > len(b)*8/153 {
			t.Fatal(len(a), n, len(b))
		}
	})
}
