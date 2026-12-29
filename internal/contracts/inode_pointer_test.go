package contracts

import "testing"

func TestClassicPointerGeometry(t *testing.T) {
	linux := uint32(0)
	for size := int64(1024); size <= 65536; size *= 2 {
		g := &InodeGeometry{CreatorOS: &linux, ClassicPointers: true, BlockSize: size, Blocks: 1 << 32, InodeSize: 256, InodesPerGroup: 32, Superblock: Span{1024, 1024}}
		fields := &InodeFields{Kind: "file", Links: 1, Size: 1 << 32}
		row := &InodeObservation{Number: 17, Descriptor: &Span{2 * size, 32}, BitmapByte: &Span{6*size + 2, 1}, Record: &Span{8*size + 4096, 256}, Fields: fields}
		m := InodeMap{Pointers: make([]InodePointer, 15)}
		for i := range m.Pointers {
			m.Pointers[i].Physical = uint32(100 + i)
		}
		if !m.ClassifyPointers(g, row) {
			t.Fatal(size)
		}
		per := uint64(size / 4)
		for i, p := range m.Pointers {
			want := uint64(i)
			count := uint64(1)
			if i >= 12 {
				count = per
				want = 12
				for j := 12; j < i; j++ {
					want += count
					count *= per
				}
			}
			if p.Offset != 40+i*4 || p.Logical != want || p.Capacity != count || int(p.Level) != max(0, i-11) {
				t.Fatal(size, i, p)
			}
		}
		if size == 65536 && m.Pointers[14].Capacity != uint64(1)<<42 {
			t.Fatal("large addressing window")
		}
		fields.Links = 0
		fields.Size = 0
		if !m.ClassifyPointers(g, row) || m.Partial() {
			t.Fatal(size, m.State)
		}
		for _, p := range m.Pointers {
			if p.State != "residual" {
				t.Fatal(p)
			}
		}
		m.Pointers[11].Physical = m.Pointers[14].Physical
		if !m.ClassifyPointers(g, row) || !m.Partial() || m.Pointers[14].State != "invalid" || m.Pointers[11].State != "invalid" {
			t.Fatal("duplicate user and index blocks")
		}
		m.Pointers[0].Physical = 8
		if !m.ClassifyPointers(g, row) || m.Pointers[0].State != "invalid" {
			t.Fatal("inode table")
		}
		fields.Flags = 0x80000
		if m.ClassifyPointers(g, row) {
			t.Fatal("extent")
		}
		fields.Flags = 0
		g.ClassicPointers = false
		if m.ClassifyPointers(g, row) {
			t.Fatal("layout unknown")
		}
		g.ClassicPointers = true
		row.Record = nil
		if m.ClassifyPointers(g, row) {
			t.Fatal("record absent")
		}
	}
}
