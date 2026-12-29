package ext4

import (
	"bytes"
	"testing"
)

// An ordinary block, two reserved blocks and a final partly used block.
func reservationEdit(rev uint32, length int64, flags uint8) inode {
	x := sampleOpenExtent(length, rev)
	le.PutUint16(x.bytes[42:], 3)
	le.PutUint32(x.bytes[28:], 32)
	for i, span := range [][3]uint32{{0, 1, 200}, {1, 2, 307}, {3, 1, 422}} {
		a := 52 + 12*i
		le.PutUint32(x.bytes[a:], span[0])
		le.PutUint16(x.bytes[a+4:], uint16(span[1])|uint16((flags>>i)&1)<<15)
		le.PutUint32(x.bytes[a+8:], span[2])
	}
	return x
}

func TestReservationEdits(t *testing.T) {
	const block = 4096
	const size = 4*block - 31
	for mask := uint8(1); mask < 7; mask++ {
		live := reservationEdit(2, size, mask)
		m, ok := committedEditRoot(live, block)
		if !ok || m.n != 3 || m.blocks != 4 {
			t.Fatal(mask, m)
		}
		var expected int64
		nw := 0
		for i, length := range []int64{block, 2 * block, block - 31} {
			if mask&(1<<i) != 0 {
				expected += length
			} else {
				nw++
			}
		}
		if m.prefixOf(m) {
			t.Fatal("reservation allowed in variable-length prefix")
		}
		if expected != m.reservedBytes(size, block) || nw != m.written() {
			t.Fatal(mask, expected, nw, m)
		}
		if _, ok := writtenEditRoot(live, block); ok {
			t.Fatal("unwritten root treated as written")
		}
		if _, ok := readEditLayout(live, block); ok {
			t.Fatal("accepted on variable-length path")
		}
		o := closedOrphan{blockSize: block}
		for delta := uint32(2); delta < 5; delta++ {
			next := reservationEdit(2+delta, size, mask)
			if !m.fixedRevision(live, next, block) || o.blockProgress(live, next) != (int(delta) <= nw) {
				t.Fatal("counter", mask, delta)
			}
			for i := 0; i < 3; i++ {
				altered := next
				altered.bytes = bytes.Clone(next.bytes)
				altered.bytes[57+12*i] ^= 128
				if m.fixedRevision(live, altered, block) || o.blockProgress(live, altered) {
					t.Fatal("changed state", mask, i)
				}
			}
		}
		if m.fixedRevision(live, reservationEdit(3, size+1, mask), block) {
			t.Fatal("changed size")
		}
	}
	for _, bad := range []inode{reservationEdit(1, size, 7), reservationEdit(1, 3*block, 2), reservationEdit(1, 513*block, 2)} {
		if _, ok := committedEditRoot(bad, block); ok {
			t.Fatal("impossible or unsupported root")
		}
	}
	big := sampleOpenExtent(32768*block, 5)
	if m, ok := writtenEditRoot(big, block); !ok || m.reserved[0] || m.blocks != 32768 {
		t.Fatal("0x8000 is written", m)
	}
}

func FuzzReservationRoot(f *testing.F) {
	f.Add(uint8(2), uint16(2), uint32(4*4096-37))
	f.Add(uint8(5), uint16(32770), uint32(512*4096))
	f.Add(uint8(7), uint16(2), uint32(1))
	f.Fuzz(func(t *testing.T, mask uint8, value uint16, n uint32) {
		mask &= 7
		v := reservationEdit(3, int64(n), mask)
		le.PutUint16(v.bytes[68:], value)
		m, ok := committedEditRoot(v, 4096)
		mask &^= 2
		if value == 32770 {
			mask |= 2
		}
		want := (value == 2 || value == 32770) && n > 3*4096 && n <= 512*4096 && mask != 7
		if ok != want {
			t.Fatalf("mask %d value %d size %d got %t", mask, value, n, ok)
		}
		if !ok {
			return
		}
		var reserved int64
		for i, size := range []int64{4096, 8192, min(int64(n)-3*4096, 4096)} {
			if mask&(1<<i) != 0 {
				reserved += size
			}
		}
		if m.reservedBytes(int64(n), 4096) != reserved || !m.fixedRevision(v, v, 4096) {
			t.Fatal(m, n, reserved)
		}
	})
}
