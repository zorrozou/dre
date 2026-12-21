package xfs

import (
	"context"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"os"
	"testing"
)

func TestBlockEncoding(t *testing.T) {
	g := geometry{block: 4096, agblocks: 24576, ags: 4, blocks: 98304, agbits: 15, inobits: 3, inopb: 8, inodeSize: 512}
	word := uint64(2<<15 | 7)
	x, e := g.physical(word, 16384)
	if e != nil || x != 49159 {
		t.Fatal(x, e)
	}
	off, e := g.inodeOffset(word<<3 | 3)
	if e != nil || off != x*4096+1536 {
		t.Fatal(off, e)
	}
	for _, bad := range []uint64{24576, 1<<15 | 24575, 4 << 15, ^uint64(0)} {
		if _, e = g.physical(bad, 2); e == nil {
			t.Fatal("encoded gap or boundary accepted", bad)
		}
	}
}
func lab(t *testing.T) *disk {
	t.Helper()
	path := os.Getenv("DRE_XFS_TEST_IMAGE")
	if path == "" {
		t.Skip("optional generated XFS image")
	}
	fd, e := os.Open(path)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { fd.Close() })
	info, e := fd.Stat()
	if e != nil || !info.Mode().IsRegular() {
		t.Fatal(e)
	}
	v, e := f.ReaderView("x", "1", fd, info.Size(), nil)
	if e != nil {
		t.Fatal(e)
	}
	m := f.Member{ID: "data", Role: "data", Version: "1", Size: info.Size(), View: v}
	volume, e := f.NewVolume("disk", "1", []f.Member{m})
	if e != nil {
		t.Fatal(e)
	}
	g, p, e := detect(context.Background(), m)
	if e != nil || !p.Matched || p.Unsupported != "" {
		t.Fatal(e, p)
	}
	d := &disk{geometry: g, m: m, vol: volume, groups: make([]ag, g.ags)}
	for index := int64(0); index < g.ags; index++ {
		for _, kind := range []bool{true, false} {
			if e = d.tree(context.Background(), index, kind); e != nil {
				t.Fatalf("group %d space %v: %v", index, kind, e)
			}
		}
	}
	return d
}
func TestImageGroups(t *testing.T) {
	d := lab(t)
	if len(d.groups[0].inodes) == 0 || !d.groups[0].filesOK {
		t.Fatal("no root group")
	}
	t.Log(d.ags, d.uuid, d.logstart, d.groups[0].inodes[0], d.groups[0].extents)
}
