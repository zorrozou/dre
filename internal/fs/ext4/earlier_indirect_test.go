package ext4

import (
	"bytes"
	"testing"
)

func TestIndirectFootprint(t *testing.T) {
	d := disk{geometry: geometry{block: 4096, bpg: 2048, groups: 4, blocks: 8192, descSize: 64}, reservedBlocks: map[int64]bool{31: true}}
	in := inode{size: 14*4096 + 1, bytes: make([]byte, 256)}
	le.PutUint32(in.bytes[28:], 32)
	le.PutUint32(in.bytes[48:], 21)
	le.PutUint32(in.bytes[88:], 30)
	page := make([]byte, 4096)
	le.PutUint32(page, 22)
	le.PutUint32(page[8:], 2077)
	grouped, err := d.singleIndirectBlocks(in, page)
	if err != nil || len(grouped) != 2 || len(grouped[0]) != 3 || len(grouped[1]) != 1 || grouped[1][0] != 29 {
		t.Fatal(grouped, err)
	}
	for _, v := range []uint32{0, 1, 21, 30, 31, 2077, 8192} {
		b := bytes.Clone(page)
		le.PutUint32(b, v)
		if _, err = d.singleIndirectBlocks(in, b); err == nil {
			t.Fatal("unexpected pointer", v)
		}
	}
	for _, i := range []int{12, len(page) - 4} {
		b := bytes.Clone(page)
		le.PutUint32(b[i:], 23)
		if _, err = d.singleIndirectBlocks(in, b); err == nil {
			t.Fatal("trailing pointer", i)
		}
	}
	for _, n := range []int{0, 1, 4095, 4097} {
		if _, err = d.singleIndirectBlocks(in, make([]byte, n)); err == nil {
			t.Fatal("short or overlong index", n)
		}
	}
}
