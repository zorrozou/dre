package xfs

import (
	"bytes"
	"context"
	"errors"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type loggedTestPage struct {
	sector  int64
	kind    uint16
	regions [][]byte
}

// A one-page directory with a root and two leaves. Put the leaves
// physically in reverse key order. Only logged fragments are available.
func tinyNode() (*disk, inode, []loggedTestPage) {
	d, data, _ := tinyLeaf()
	d.agblocks, d.ags, d.agbits = 256, 1, 8
	first := uint64(firstLeafByte / 512)
	in := inode{number: 224, lsn: 8, mode: directory, links: 2, size: 512, format: extents, count: 3}
	in.body = bytes.Join([][]byte{rtHistoryExtent(0, 100, 1, false), rtHistoryExtent(first, 102, 3, false), rtHistoryExtent(2*first, 108, 1, false)}, nil)
	pages := []loggedTestPage{{100, leafDataType, data}}
	makePage := func(kind uint16, sector uint64) []byte {
		tag := bytes.Clone(data[0])
		le.PutUint16(tag[2:], 2)
		le.PutUint16(tag[4:], kind<<11)
		le.PutUint64(tag[8:], sector)
		le.PutUint32(tag[20:], 1)
		buf := make([]byte, 128)
		pages = append(pages, loggedTestPage{int64(sector), kind, [][]byte{tag, buf}})
		return buf
	}
	da := func(kind, magic uint16, sector uint64, prev, next uint32, field uint16, words ...uint32) {
		h := makePage(kind, sector)
		be.PutUint32(h, next)
		be.PutUint32(h[4:], prev)
		be.PutUint16(h[8:], magic)
		be.PutUint64(h[16:], sector)
		copy(h[32:], d.meta)
		be.PutUint64(h[48:], 224)
		be.PutUint16(h[56:], uint16(len(words)/2))
		be.PutUint16(h[58:], field)
		for i, x := range words {
			be.PutUint32(h[64+4*i:], x)
		}
	}
	logical := uint32(first)
	da(dirNodeType, 0x3ebe, 102, 0, 0, 1, 97, logical+2, 5934, logical+1)
	da(dirLeafNType, 0x3dff, 104, 0, logical+1, 0, 46, 8, 97, 12)
	da(dirLeafNType, 0x3dff, 103, logical+2, 0, 1, 100, 0, 5934, 10)
	h := makePage(dirFreeType, 108)
	copy(h, "XDF3")
	be.PutUint64(h[8:], 108)
	copy(h[24:], d.meta)
	be.PutUint64(h[40:], 224)
	be.PutUint32(h[52:], 1)
	be.PutUint32(h[56:], 1)
	be.PutUint16(h[64:], 400)
	return d, in, pages
}

func loadTinyNode(ctx context.Context, d *disk, pages []loggedTestPage) error {
	for _, p := range pages {
		k := dirVersion{8, p.sector * 512}
		add := d.rememberNode
		if p.kind == leafDataType {
			add = d.rememberLeaf
		}
		if e := add(ctx, k, p.kind, p.regions); e != nil {
			return e
		}
	}
	return nil
}

func TestNodeLogEvidence(t *testing.T) {
	ctx := context.Background()
	d, old, pages := tinyNode()
	if e := loadTinyNode(ctx, d, pages); e != nil {
		t.Fatal(e)
	}
	rows, e := d.nodeNames(ctx, old, 128)
	if e != nil || len(rows) != 1 || rows[0] != (entry{name: "a", kind: 1, number: 309}) {
		t.Fatal(e, rows)
	}
	for _, parent := range []uint64{0, 129} {
		if _, e = d.nodeNames(ctx, old, parent); !errors.Is(e, f.ErrCorrupt) {
			t.Fatal(parent, e)
		}
	}
	canceled, stop := context.WithCancel(ctx)
	stop()
	if _, e = d.nodeNames(canceled, old, 128); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	old.lsn = 9
	if _, e = d.nodeNames(ctx, old, 128); !errors.Is(e, f.ErrGap) {
		t.Fatal(e)
	}
}

func TestNodePageIsolation(t *testing.T) {
	ctx := context.Background()
	for i := 0; i < 5; i++ {
		for mode := 0; mode < 5; mode++ {
			d, in, pages := tinyNode()
			p := pages[i]
			switch mode {
			case 0:
				pages = append(pages[:i], pages[i+1:]...)
			case 1:
				pages = append(pages, p)
			case 2:
				pages[i].regions[0][2]++
			case 3:
				pages[i].sector++
			case 4:
				if i == 0 {
					p.kind = dirNodeType
				} else {
					p.kind = leafDataType
				}
				pages = append(pages, p)
			}
			if e := loadTinyNode(ctx, d, pages); e != nil {
				t.Fatal(e)
			}
			if rows, e := d.nodeNames(ctx, in, 128); e == nil || len(rows) > 0 {
				t.Fatalf("page %d change %d: %v %v", i, mode, rows, e)
			}
		}
	}
	for i, offsets := range [][]int{
		{0, 15, 30, 47, 51, 65, 73, 74, 81, 95, 104, 105, 111, 113, 115},
		{3, 7, 9, 10, 23, 37, 55, 57, 59, 62, 67, 71, 75, 79},
		{3, 7, 9, 11, 23, 45, 55, 57, 59, 61, 67, 71, 75, 79},
		{3, 7, 9, 11, 23, 38, 55, 57, 59, 61, 71, 75, 79},
		{3, 15, 33, 47, 51, 55, 59, 63, 65},
	} {
		for _, off := range offsets {
			d, in, pages := tinyNode()
			pages[i].regions[1][off] ^= 1
			if e := loadTinyNode(ctx, d, pages); e != nil {
				t.Fatal(e)
			}
			if rows, e := d.nodeNames(ctx, in, 128); e == nil || len(rows) > 0 {
				t.Fatalf("page %d offset %d: %v %v", i, off, rows, e)
			}
		}
	}
	d, in, pages := tinyNode()
	d.nodeBytes = leafMemory - d.dirBlock
	if e := loadTinyNode(ctx, d, pages); e != nil {
		t.Fatal(e)
	}
	if _, e := d.nodeNames(ctx, in, 128); !d.nodeLimit || !errors.Is(e, f.ErrGap) || d.leafLimit || len(d.leafPages) != 1 || d.nodePages != nil {
		t.Fatal(e)
	}
}

func TestNodePaddingAndIdentity(t *testing.T) {
	ctx := context.Background()
	for _, off := range []int{76, 103, 106} {
		d, in, pages := tinyNode()
		pages[0].regions[1][off] ^= 1
		if e := loadTinyNode(ctx, d, pages); e != nil {
			t.Fatal(e)
		}
		rows, e := d.nodeNames(ctx, in, 128)
		if e != nil {
			t.Fatal(e)
		}
		switch off {
		case 76: // Unused alignment, not a field.
			if len(rows) != 1 || rows[0].number != 309 {
				t.Fatal(rows)
			}
		case 103: // A structurally valid but different inode needs its own history.
			if len(rows) != 1 || rows[0].number != 308 {
				t.Fatal(rows)
			}
			s := &scanner{d: d, hist: map[uint64][]inode{309: {{number: 309}}}}
			if s.linkedBeforeRetirement(rows[0], 8, 9) {
				t.Fatal("wrong child")
			}
		case 106: // Kind zero supplies no evidence of a regular file.
			if len(rows) != 0 {
				t.Fatal(rows)
			}
		}
	}
}

func TestNodeLayoutLimits(t *testing.T) {
	for i, change := range []func(*disk, *inode){
		func(d *disk, in *inode) { in.format = btree },
		func(d *disk, in *inode) { in.count++ },
		func(d *disk, in *inode) { in.size = 17 * d.dirBlock },
		func(d *disk, in *inode) { in.size++ },
		func(d *disk, in *inode) { in.size *= 2 },
		func(d *disk, in *inode) { d.dirBlock = 0 },
		func(d *disk, in *inode) { d.block = 0 },
		func(d *disk, in *inode) { d.dirBlock = 768 },
		func(d *disk, in *inode) { in.body[0] |= 128 },
		func(d *disk, in *inode) {
			copy(in.body[32:], rtHistoryExtent(2*uint64(firstLeafByte/512), 104, 1, false))
		},
		func(d *disk, in *inode) {
			copy(in.body[32:], rtHistoryExtent(2*uint64(firstLeafByte/512)+1, 108, 1, false))
		},
		func(d *disk, in *inode) {
			copy(in.body[16:], rtHistoryExtent(uint64(firstLeafByte/512), 102, 2, false))
		},
		func(d *disk, in *inode) {
			copy(in.body[16:], rtHistoryExtent(uint64(firstLeafByte/512), 102, 17, false))
		},
	} {
		d, in, _ := tinyNode()
		change(d, &in)
		if _, e := d.nodeLayout(context.Background(), in); e == nil {
			t.Fatal(i)
		}
	}
}

func FuzzNodeLog(fz *testing.F) {
	fz.Add([]byte{})
	fz.Add([]byte{2, 71, 1})
	fz.Add([]byte{3, 59, 1, 4, 55, 3})
	fz.Fuzz(func(t *testing.T, edits []byte) {
		ctx := context.Background()
		d, old, pages := tinyNode()
		areas := [][]byte{old.body}
		for _, p := range pages {
			areas = append(areas, p.regions...)
		}
		for i := 0; i+2 < min(384, len(edits)); i += 3 {
			buf := areas[int(edits[i])%len(areas)]
			buf[int(edits[i+1])%len(buf)] ^= edits[i+2]
		}
		if e := loadTinyNode(ctx, d, pages); e != nil {
			return
		}
		hits, e := d.nodeNames(ctx, old, 128)
		if e != nil && len(hits) != 0 {
			t.Fatal("partial hints on invalid index")
		}
	})
}
