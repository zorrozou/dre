package ext4

import (
	"testing"
)

func FuzzDetachedExtentPage(fz *testing.F) {
	b := make([]byte, 1024)
	le.PutUint16(b, 0xf30a)
	le.PutUint16(b[2:], 2)
	le.PutUint16(b[4:], 84)
	le.PutUint16(b[16:], 1)
	le.PutUint32(b[20:], 9)
	le.PutUint32(b[24:], 3)
	le.PutUint16(b[28:], 32769)
	le.PutUint32(b[32:], 10)
	fz.Add(b)
	fz.Add([]byte{})
	fz.Fuzz(func(t *testing.T, buf []byte) {
		if len(buf) > 65536 {
			return
		}
		entries, e := decodeLeaf(buf, 7, 1<<22)
		if e != nil || len(entries) == 0 {
			return
		}
		if len(entries) != (int(u16(buf, 2))) || int(u16(buf, 4)) != (len(buf)-12)/12 {
			t.Fatal(entries)
		}
		var end, total int64
		for _, r := range entries {
			if r.logical < end || r.count < 1 || r.count > 32768 || r.physical < 1 ||
				r.physical+r.count > 1<<22 || r.physical <= 7 && r.physical+r.count > 7 {
				t.Fatal(r)
			}
			end = r.logical + r.count
			total += r.count
			if end > 1<<32 || total > 1<<20 {
				t.Fatal(r)
			}
		}
	})
}
