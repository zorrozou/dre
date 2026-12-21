package xfs

import (
	"context"
	"hash/crc32"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestNoTruncateAsEmpty(t *testing.T) {
	now := inode{gen: 8, birth: 1, lsn: 4}
	unlinked := inode{gen: 7, birth: 1, lsn: 3, mode: regular, format: extents}
	if _, ok := previous(now, []inode{now, unlinked}); ok {
		t.Fatal("unconfirmed empty")
	}
	live := unlinked
	live.lsn = 2
	live.links = 1
	live.size = 1024
	if _, ok := previous(now, []inode{now, unlinked, live}); ok {
		t.Fatal("truncated file")
	}
	live.size = 0
	if _, ok := previous(now, []inode{now, unlinked, live}); !ok {
		t.Fatal("confirmed empty")
	}
}

func TestSparseInodeChunk(t *testing.T) {
	d := disk{geometry: geometry{ags: 1, agbits: 12, inobits: 3}, groups: []ag{{filesOK: true, inodes: []chunk{{first: 64, holes: 2, free: 1 << 9}}}}}
	for i := uint64(0); i < 160; i++ {
		valid, free := d.slot(i)
		if valid != (i >= 64 && i < 128 && (i < 68 || i >= 72)) || free != (i == 73) {
			t.Fatal(i, valid, free)
		}
	}
}
func TestLabCursor(t *testing.T) {
	d := lab(t)
	ctx := context.Background()
	p, e := (Driver{}).Probe(ctx, d.vol)
	if e != nil {
		t.Fatal(e)
	}
	var cursor uint64
	seen := map[f.Key]bool{}
	for i := 0; i < 128; i++ {
		s, e := (Driver{}).Open(ctx, d.vol, p)
		if e != nil {
			t.Fatal(e)
		}
		b, e := s.Next(ctx, cursor, 1)
		if e != nil || len(b.Objects) > 1 || len(b.Issues) > 0 {
			t.Fatal(e, b.Issues)
		}
		for _, o := range b.Objects {
			if seen[o.Key] {
				t.Fatal("duplicate", o.Key)
			}
			seen[o.Key] = true
		}
		if b.Done {
			if len(seen) == 0 {
				t.Fatal("nothing found")
			}
			return
		}
		if b.Next <= cursor {
			t.Fatal(cursor)
		}
		cursor = b.Next
	}
	t.Fatal("too many batches")
}

func FuzzMetadata(t *testing.F) {
	t.Add([]byte{1, 0, 0, 0, 0, 1, 1, 0, 96, 'a', 1, 0, 0, 0, 2})
	t.Add(make([]byte, 512))
	t.Fuzz(func(t *testing.T, p []byte) {
		if len(p) > 65536 {
			return
		}
		d := disk{geometry: geometry{block: 4096, ags: 1, agblocks: 32768, blocks: 32768, agbits: 15, ftype: true, meta: make([]byte, 16), uuid: make([]byte, 16), inodeSize: 512, inopb: 8, inobits: 3}}
		_, _, _ = d.short(inode{size: int64(len(p)), body: p})
		_, _ = d.extent(p)
		_, _ = d.decodeCore(p, 0, be)
		_, _ = d.decodeCore(p, 0, le)
		b := make([]byte, 512)
		copy(b[64:], p)
		copy(b, "XDD3")
		le.PutUint32(b[4:], crc32.Checksum(b, table))
		_, _ = d.dirData(b, 0, 0)
		data := make([]byte, 512)
		copy(data, p)
		h := make([]byte, 512)
		be.PutUint32(h, 0xfeedbabe)
		be.PutUint32(h[4:], 1)
		be.PutUint32(h[8:], 2)
		be.PutUint32(h[12:], 512)
		be.PutUint32(h[16:], 1)
		be.PutUint32(h[300:], 1)
		be.PutUint32(h[320:], 32768)
		be.PutUint32(h[40:], uint32(1+data[11]%42))
		copy(h[44:], data[:4])
		be.PutUint32(data, 1)
		le.PutUint32(h[32:], crc32.Update(crc32.Checksum(h[:328], table), table, data))
		_, _ = d.parseLog(h, data, 0)
	})
}
