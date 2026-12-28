package jbd2_test

import (
	"bytes"
	"testing"

	"github.com/zorrozou/dre/internal/fs/ext4/jbd2"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// One committed descriptor followed by a second with two tags. Both
// sequence numbers and the position of the empty slot can wrap.
func openRing(start int, id uint32) []byte {
	const n = 10
	ring := make([]byte, bs*n)
	at := func(i int) uint32 { return 1 + uint32((i+start-1)%(n-1)) }
	page := func(i int) []byte { p := int(at(i)) * bs; return ring[p : p+bs] }
	s := ring[:bs]
	copy(s, block(4, 0))
	for i, v := range map[int]uint32{12: bs, 16: n, 20: 1, 24: id + 1, 40: 19, 64: 1} {
		order.PutUint32(s[i:], v)
	}
	s[80] = 4
	copy(s[48:], uuid)
	pin(ring, at(7))
	desc := func(i int, seq uint32, targets ...uint32) {
		d := page(i)
		copy(d, block(1, seq))
		for j, b := range targets {
			body := page(i + j + 1)
			body[41] = byte(b)
			flags := uint32(2)
			if j+1 == len(targets) {
				flags |= 8
			}
			tag := d[12+16*j:]
			order.PutUint32(tag, b)
			order.PutUint32(tag[4:], flags)
			order.PutUint32(tag[12:], crc(uuid, d[8:12], body))
		}
		resign(d, bs-4)
	}
	desc(0, id-1, 14)
	c := page(2)
	copy(c, block(2, id-1))
	resign(c, 16)
	desc(3, id, 23, 25)
	return ring
}

func readOpen(t *testing.T, ring []byte) (jbd2.Uncommitted, error) {
	t.Helper()
	v, e := f.ReaderView("open", "v1", bytes.NewReader(ring), int64(len(ring)), nil)
	if e != nil {
		t.Fatal(e)
	}
	return jbd2.CheckUncommitted(t.Context(), v, uuid, bs, 100)
}

func TestUncommitted(t *testing.T) {
	for start := 1; start < 10; start++ {
		for _, id := range []uint32{0, 1, 23, 0xffffffff} {
			r := openRing(start, id)
			tail, e := readOpen(t, r)
			if e != nil || tail.Sequence != id || tail.EmptySlot != uint32(1+(start+5)%9) || tail.Head != uint32(1+(start+6)%9) || tail.Earlier != 1 || len(tail.Blocks) != 2 || tail.Blocks[1].Target != 25 {
				t.Fatalf("%d %d: %+v %v", start, id, tail, e)
			}
			idx := scan(t, r)
			if len(idx.Transactions) != 0 || idx.Barrier == "" {
				t.Fatal(idx)
			}
		}
	}
	for _, kind := range []string{"duplicate", "occupied", "committed", "head", "short", "earlier", "foreign", "spare", "descriptor", "data", "older"} {
		r := openRing(1, 7)
		switch kind {
		case "duplicate":
			d := r[4*bs : 5*bs]
			order.PutUint32(d[28:], 23)
			resign(d, bs-4)
		case "occupied":
			r[7*bs+900] = 2
		case "committed":
			c := r[7*bs : 8*bs]
			copy(c, block(2, 7))
			resign(c, 16)
			if idx := scan(t, r); len(idx.Transactions) != 2 {
				t.Fatal(idx)
			}
		case "head":
			pin(r, 9)
		case "short":
			r = r[:len(r)-1]
		case "earlier":
			r[2*bs+98] ^= 5
		case "foreign":
			order.PutUint32(r[64:], 2)
			pin(r, 8)
		case "spare":
			r[9*bs+801] ^= 1
		case "descriptor":
			r[4*bs+500] ^= 1
		case "data":
			r[6*bs+3] ^= 1
		case "older":
			clear(r[bs : 4*bs])
		}
		if x, e := readOpen(t, r); e == nil || len(x.Blocks) != 0 {
			t.Fatalf("%s: %+v", kind, x)
		}
	}
}

func FuzzUncommitted(fz *testing.F) {
	fz.Add(uint32(0), byte(1), uint16(7001), []byte{11})
	fz.Add(^uint32(0), byte(8), uint16(8000), []byte{})
	fz.Fuzz(func(t *testing.T, id uint32, start byte, off uint16, mut []byte) {
		r := openRing(1+int(start)%9, id)
		copy(r[int(off)%len(r):], mut)
		u, e := readOpen(t, r)
		if e != nil {
			if len(u.Blocks) != 0 {
				t.Fatal(u)
			}
			return
		}
		if u.Earlier < 1 || len(u.Blocks) == 0 || u.EmptySlot < 1 || u.EmptySlot >= 10 || !bytes.Equal(r[u.EmptySlot*bs:(1+u.EmptySlot)*bs], make([]byte, bs)) {
			t.Fatal(u)
		}
		idx := scan(t, r)
		if len(idx.Transactions) != 0 {
			t.Fatal(idx)
		}
	})
}
