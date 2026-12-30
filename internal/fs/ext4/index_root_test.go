package ext4

import "testing"

func testRoot(size int, metadata bool) (*disk, inode, []byte) {
	d := &disk{geometry: geometry{block: int64(size), inodes: 500, filetype: true, metadata: metadata}}
	in := inode{num: 29, flags: 0x1000, seed: 12345, size: 3 * d.block}
	b := make([]byte, size)
	le.PutUint32(b, 29)
	le.PutUint16(b[4:], 12)
	b[6], b[7], b[8] = 1, 2, '.'
	le.PutUint32(b[12:], 2)
	le.PutUint16(b[16:], uint16(size-12))
	b[18], b[19], b[20], b[21] = 2, 2, '.', '.'
	b[28], b[29] = 1, 8
	limit := (size - 32) / 8
	if metadata {
		limit--
	}
	le.PutUint16(b[32:], uint16(limit))
	le.PutUint16(b[34:], 2)
	le.PutUint32(b[36:], 2)
	le.PutUint32(b[40:], 8)
	le.PutUint32(b[44:], 1)
	if metadata {
		b[size-8], b[size-5] = 12, 0xde
		le.PutUint32(b[size-4:], rawCRC(rawCRC(in.seed, b[:48]), b[size-8:]))
	}
	return d, in, b
}

func TestIndexRoot(t *testing.T) {
	for _, metadata := range []bool{false, true} {
		for _, size := range []int{1024, 2048, 4096, 65536} {
			d, in, b := testRoot(size, metadata)
			if !d.validIndexRoot(b, in, 2) || d.validIndexRoot(b, in, 1) || d.validIndexRoot(b[1:], in, 2) {
				t.Fatal(size, metadata)
			}
			for _, i := range []int{0, 7, 16, 24, 29, 32, 34, 36, 44} {
				x := append([]byte(nil), b...)
				if i == 36 || i == 44 {
					x[i] = 0
				} else {
					x[i] ^= 1
				}
				if d.validIndexRoot(x, in, 2) {
					t.Fatal(i, metadata)
				}
			}
			// The used hash entries and the index tail are covered independently
			// of unused space. The apparent leaf marker is not a leaf trailer.
			b[80] ^= 1
			if !d.validIndexRoot(b, in, 2) {
				t.Fatal(size, metadata)
			}
			b[size-5] ^= 1
			if d.validIndexRoot(b, in, 2) == metadata {
				t.Fatal("index checksum")
			}
		}
	}
}

func FuzzIndexRoot(fz *testing.F) {
	for _, metadata := range []bool{false, true} {
		_, _, b := testRoot(1024, metadata)
		fz.Add(b, metadata)
	}
	fz.Fuzz(func(t *testing.T, b []byte, metadata bool) {
		if len(b) > 65536 {
			return
		}
		d := &disk{geometry: geometry{block: int64(len(b)), inodes: 500, filetype: true, metadata: metadata}}
		in := inode{num: 29, flags: 0x1000, seed: 12345, size: 3 * d.block}
		if d.validIndexRoot(b, in, 2) && (!directoryIndex(b, in.seed, metadata) || b[30] == 0 && u16(b, 34) != 2) {
			t.Fatal("unchecked root")
		}
	})
}
