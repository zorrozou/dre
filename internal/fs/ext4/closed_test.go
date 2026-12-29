package ext4

import (
	"bytes"
	"errors"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestStableOrphanMapping(t *testing.T) {
	b := make([]byte, 256)
	le.PutUint16(b[128:], 32)
	a := inode{num: 25, kind: modeFile, size: 65, flags: inlineFlag, links: 1, gen: 31, bytes: b}
	copyInode := func() inode {
		v := a
		v.links = 0
		v.bytes = bytes.Clone(a.bytes)
		return v
	}
	c := copyInode()
	c.dtime = 15 // legacy next inode
	if !sameUnlinkedFile(a, c) {
		t.Fatal("unchanged inline value")
	}
	for _, change := range []func(*inode){
		func(v *inode) { v.gen++ }, func(v *inode) { v.num++ }, func(v *inode) { v.size++ }, func(v *inode) { v.kind = modeDir },
		func(v *inode) { v.flags = extentFlag }, func(v *inode) { v.bytes = v.bytes[:128] },
	} {
		v := copyInode()
		change(&v)
		if sameUnlinkedFile(a, v) {
			t.Fatal("changed record accepted")
		}
	}
	for _, i := range []int{16, 28, 40, 99, 116, 128, 136, 144, 151, 160, 255} {
		v := copyInode()
		if i == 128 {
			v.bytes[i] = 0
		} else {
			v.bytes[i]++
		}
		if sameUnlinkedFile(a, v) {
			t.Fatal("changed offset", i)
		}
	}
	for _, bad := range []uint32{eaInodeFlag, encryptedFlag, 0x4, extentFlag | inlineFlag} {
		v := a
		v.flags = bad
		if sameUnlinkedFile(v, v) {
			t.Fatal("unsupported representation", bad)
		}
	}
}

func TestProofWindowAndBound(t *testing.T) {
	interval := closedOrphan{release: 3, latest: 4, unlink: 7}
	for k := 0; k < 10; k++ {
		if interval.present(k) != (k >= 4 && k <= 7) {
			t.Fatal(k)
		}
	}
	d := &disk{geometry: geometry{block: 4096, blocks: 2, metadata: true, journalInode: 8}}
	h := &history{}
	if _, e := interval.prove(t.Context(), d, h, inode{}, maxCloseWindow+4); !errors.Is(e, f.ErrCorrupt) {
		t.Fatal(e)
	}
	interval.reads = maxCloseReads
	p := closeProof{d, h, 3, &interval}
	if _, e := p.page(t.Context(), 1, false); !errors.Is(e, f.ErrGap) {
		t.Fatal(e)
	}
}
