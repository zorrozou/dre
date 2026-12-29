package ext4

import (
	"bytes"
	"context"
	"errors"
	f "github.com/zorrozou/dre/pkg/fsdriver"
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
	inspect := func(raw []byte) (map[int64][]int64, error) {
		v, e := d.indirectBlocks(context.Background(), in, func(no int64) ([]byte, error) {
			if no != 30 {
				t.Fatalf("read unregistered index %d", no)
			}
			return raw, nil
		})
		if e != nil {
			return nil, e
		}
		return v.groups, nil
	}
	grouped, err := inspect(page)
	if err != nil || len(grouped) != 2 || len(grouped[0]) != 3 || len(grouped[1]) != 1 || grouped[1][0] != 29 {
		t.Fatal(grouped, err)
	}
	for _, v := range []uint32{0, 1, 21, 30, 31, 2077, 8192} {
		b := bytes.Clone(page)
		le.PutUint32(b, v)
		if _, err = inspect(b); err == nil {
			t.Fatal("unexpected pointer", v)
		}
	}
	for _, i := range []int{12, len(page) - 4} {
		b := bytes.Clone(page)
		le.PutUint32(b[i:], 23)
		if _, err = inspect(b); err == nil {
			t.Fatal("trailing pointer", i)
		}
	}
	for _, n := range []int{0, 1, 4095, 4097} {
		if _, err = inspect(make([]byte, n)); err == nil {
			t.Fatal("short or overlong index", n)
		}
	}
}

func TestTripleSparseFootprint(t *testing.T) {
	const width = 1024
	const start = 12 + 256 + 256*256
	d := disk{geometry: geometry{block: width, first: 1, bpg: 2048, groups: 4, blocks: 8192, descSize: 64}, reservedBlocks: map[int64]bool{32: true}}
	in := inode{size: (start+1)*width - 35, bytes: make([]byte, 256)}
	le.PutUint32(in.bytes[28:], 10)
	le.PutUint32(in.bytes[40:], 20)
	le.PutUint32(in.bytes[96:], 100)
	read := func(no int64) ([]byte, error) {
		a := make([]byte, width)
		switch no {
		case 100, 101:
			le.PutUint32(a, uint32(no+1))
		case 102:
			le.PutUint32(a, 4101)
		default:
			t.Fatalf("unexpected page %d", no)
		}
		return a, nil
	}
	ctx := context.Background()
	v, e := d.indirectBlocks(ctx, in, read)
	if e != nil || v.indexes != 3 || v.depth != 3 || len(v.groups) != 2 || len(v.groups[0]) != 4 || len(v.groups[2]) != 1 || v.groups[2][0] != 4 {
		t.Fatal(v, e)
	}
	for _, tc := range []struct {
		name string
		page int64
		at   int
		to   uint32
	}{
		{"cycle", 101, 0, 100}, {"overlap", 102, 0, 20}, {"index as data", 102, 0, 101},
		{"metadata", 102, 0, 32}, {"out of range", 102, 0, 8192}, {"empty branch", 101, 0, 0},
		{"empty leaf", 102, 0, 0}, {"after end", 102, 4, 23}, {"extra branch", 100, 1020, 100},
	} {
		t.Run(tc.name, func(t *testing.T) {
			edited := in
			edited.bytes = bytes.Clone(in.bytes)
			if tc.to == 0 {
				le.PutUint32(edited.bytes[28:], uint32(2*(tc.page-98)))
			}
			if _, e := d.indirectBlocks(ctx, edited, func(no int64) ([]byte, error) {
				raw, err := read(no)
				if no == tc.page {
					le.PutUint32(raw[tc.at:], tc.to)
				}
				return raw, err
			}); e == nil {
				t.Fatal("accepted inconsistent mapping")
			}
		})
	}
	for _, sectors := range []uint32{0, 1, 8, 11, 12, 2*maxIndirectBlocks + 2} {
		edited := in
		edited.bytes = bytes.Clone(in.bytes)
		le.PutUint32(edited.bytes[28:], sectors)
		if _, e := d.indirectBlocks(ctx, edited, read); e == nil {
			t.Fatal("accepted sector count", sectors)
		}
	}
	huge := in
	huge.size = (start+256*256*256)*width + 1
	if _, e := d.indirectBlocks(ctx, huge, read); !errors.Is(e, f.ErrCorrupt) {
		t.Fatal(e)
	}
	if _, e := d.indirectBlocks(ctx, in, func(no int64) ([]byte, error) {
		if no == 101 {
			return nil, f.ErrGap
		}
		return read(no)
	}); !errors.Is(e, f.ErrGap) {
		t.Fatal(e)
	}
	interrupted, cancel := context.WithCancel(ctx)
	defer cancel()
	if _, e := d.indirectBlocks(interrupted, in, func(no int64) ([]byte, error) {
		if no == 101 {
			cancel()
		}
		return read(no)
	}); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	limit := indirectFootprint{disk: &d, end: start + 1, read: read, indexes: maxIndirectBytes / width, seen: map[int64]bool{}, groups: map[int64][]int64{}}
	if e := limit.walk(ctx, 100, 3, start, 256*256*256); !errors.Is(e, f.ErrGap) {
		t.Fatal(e)
	}
}
