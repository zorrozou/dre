package xfs

import (
	"bytes"
	"hash/crc32"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func sharedRetirementExample() (inode, []inode) {
	first := inode{number: 135, gen: 7, birth: 83, lsn: 10, mode: regular, format: extents, links: 1, size: 6 * 4096, count: 1, forkBlocks: 6, body: make([]byte, 16), releaseMapped: true}
	be.PutUint64(first.body[8:], 64<<21|6)
	last := first
	last.lsn, last.body = 20, bytes.Clone(first.body)
	unlink := last
	unlink.lsn, unlink.links, unlink.releaseMapped, unlink.coreOnly, unlink.body = 30, 0, false, true, nil
	clear := unlink
	clear.lsn, clear.count, clear.size, clear.forkBlocks, clear.releaseMapped, clear.coreOnly = 40, 0, 0, 0, true, false
	end := clear
	end.lsn, end.mode, end.gen = 50, 0, 8
	now := end
	now.body = make([]byte, 336)
	copy(now.body, first.body)
	now.releaseMapped = false
	return now, []inode{end, clear, unlink, last, first}
}

func TestSharedRetirementChain(t *testing.T) {
	now, h := sharedRetirementExample()
	if !sharedRetirementChain(now, h, 60) || sharedRetirementChain(now, h, 50) || sharedRetirementChain(now, h[:4], 60) || sharedRetirementChain(now, append(h, h[4]), 60) {
		t.Fatal("chain boundary")
	}
	for index := 0; index < 6; index++ {
		for i, change := range []func(*inode){
			func(v *inode) { v.number++ }, func(v *inode) { v.gen++ }, func(v *inode) { v.birth++ }, func(v *inode) { v.links++ },
			func(v *inode) { v.size++ }, func(v *inode) { v.count++ }, func(v *inode) { v.realtime = true }, func(v *inode) { v.attributeCount++ },
			func(v *inode) { v.mode = directory }, func(v *inode) { v.format = btree }, func(v *inode) { v.lsn = 0 }, func(v *inode) { v.forkBlocks++ },
			func(v *inode) {
				if len(v.body) > 0 {
					v.body[0] ^= 1
				} else {
					v.body = []byte{0}
				}
			},
		} {
			x, y := sharedRetirementExample()
			slots := append(y, x)
			change(&slots[index])
			if sharedRetirementChain(slots[5], slots[:5], 60) {
				t.Fatal("accepted", index, i)
			}
		}
	}
}

func TestSharedRetirement(t *testing.T) {
	const b = 4096
	ctx := t.Context()
	now, h := sharedRetirementExample()
	peer := h[3]
	peer.number, peer.gen, peer.birth, peer.forkBlocks, peer.size = 136, 91, 123, 2, 2*b
	peer.body = make([]byte, 16)
	be.PutUint64(peer.body[8:], 66<<21|2)
	image := make([]byte, 128*b)
	id := []byte("1234567890abcdef")
	p := image[136*512 : 137*512]
	be.PutUint16(p, 0x494e)
	be.PutUint16(p[2:], regular)
	p[4], p[5] = 3, extents
	be.PutUint32(p[16:], 1)
	be.PutUint64(p[56:], uint64(peer.size))
	be.PutUint64(p[64:], peer.forkBlocks)
	be.PutUint32(p[76:], 1)
	be.PutUint32(p[92:], peer.gen)
	be.PutUint64(p[112:], peer.lsn)
	be.PutUint64(p[144:], peer.birth)
	be.PutUint64(p[152:], peer.number)
	copy(p[160:], id)
	copy(p[176:], peer.body)
	le.PutUint32(p[100:], crc32.Checksum(p, table))
	v, e := f.ReaderView("data", "shared-test", bytes.NewReader(image), int64(len(image)), nil)
	if e != nil {
		t.Fatal(e)
	}
	d := &disk{geometry: geometry{id: "test", meta: id, agblocks: 128, ags: 1, blocks: 128, agbits: 7, inobits: 3, block: b, inodeSize: 512, inopb: 8, sector: 512, aliasRelease: true, reflink: true},
		m: f.Member{ID: "data", Size: 128 * b, View: v}, groups: []ag{{filesOK: true, spaceOK: true, inodes: []chunk{{first: 128, free: 1 << 7}}, extents: []region{{64, 66}, {68, 70}}}}, logHead: 60, cleanEndpoint: true}
	del := f.Link{Path: "data/gone", Parent: "131", Visibility: f.Deleted, Change: f.NameChange{Timeline: "xlog", Kind: f.LastUnlink, Observed: 20, Changed: 30}}
	s := scanner{d: d, links: map[uint64][]f.Link{135: {del}}, hist: map[uint64][]inode{135: h, 136: {peer}}}
	check := func(label string, want bool) {
		t.Helper()
		s.usage, e = s.claims(ctx)
		if e != nil {
			t.Fatal(e)
		}
		old, proof, e := s.sharedRetirement(ctx, now, h)
		if e != nil || (proof != nil) != want || want && (old.lsn != 20 || proof.Check != "XFS shared retirement") {
			t.Fatalf("%s: %+v %v", label, proof, e)
		}
	}
	check("direct", true)
	for _, links := range [][]f.Link{nil, {del, del}, {{Parent: "131", Proven: true, Visibility: f.Visible}}, {{Parent: "131", Visibility: f.Deleted, Change: f.NameChange{Timeline: "xlog", Kind: f.LastUnlink, Observed: 10, Changed: 30}}}} {
		s.links[135] = links
		check("name change", false)
	}
	s.links[135] = []f.Link{del}
	s.hist[136] = nil
	check("missing peer", false)
	s.hist[136] = []inode{peer, peer}
	check("duplicate peer", false)
	s.hist[136] = []inode{peer}
	extra := peer
	extra.number = 137
	s.hist[137] = []inode{extra}
	check("extra claim", false)
	delete(s.hist, 137)
	p[190] ^= 1
	check("disk disagrees", false)
	p[190] ^= 1
	d.groups[0].inodes[0].free |= 1 << 8
	check("released peer", false)
	d.groups[0].inodes[0].free = 1 << 7
	d.groups[0].extents = []region{{64, 70}}
	check("whole free", false)
	d.groups[0].extents = []region{{64, 66}, {68, 70}}
	check("rechecked", true)
	d.activeTail = 1
	check("active", false)
	d.activeTail = 0
	d.external = true
	check("external", false)
}

func FuzzSharedRetirement(fz *testing.F) {
	fz.Add(uint64(0), uint64(0), uint64(0), byte(0))
	fz.Add(uint64(23), uint64(31), uint64(17), byte(1))
	fz.Fuzz(func(t *testing.T, p, q, n uint64, which byte) {
		now, h := sharedRetirementExample()
		i := int(which) % 5
		h[i].birth ^= p
		h[i].lsn ^= q
		be.PutUint64(now.body[8:], u64(now.body, 8)^n)
		if sharedRetirementChain(now, h, 60) && (p != 0 || n != 0 || h[i].lsn == 0) {
			t.Fatal("unstable owner or residue")
		}
		a, m, z := f.Run{Span: f.Span{Length: int64(p)}, Member: "m", Physical: 4096, State: f.Data}, f.Run{Span: f.Span{Offset: int64(p), Length: int64(q)}, State: f.Missing}, f.Run{Span: f.Span{Offset: int64(p + q), Length: int64(n)}, Member: "m", Physical: 4096 + int64(p+q), State: f.Data}
		area := f.Span{Offset: 4096, Length: int64(p + q + n)}
		if held, ok := sharedInterior([]f.Run{a, m, z}, area, "m"); ok && (!area.Contains(held) || held.Offset <= area.Offset || held.End() >= area.End()) {
			t.Fatal(held)
		}
	})
}
