package xfs

import (
	"bytes"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
	"testing"
)

func TestWideMarker(t *testing.T) {
	id := []byte("test-volume-1234")
	d := disk{geometry: geometry{wideRelease: true, uuid: id}}
	h, b := make([]byte, 512), make([]byte, 3584)
	be.PutUint64(h[16:], 1<<32)
	be.PutUint64(h[24:], 1<<32)
	be.PutUint32(h[44:], 0xb0c0d0d0)
	be.PutUint32(h[300:], 1)
	copy(h[304:], id)
	be.PutUint32(h[320:], 32768)
	for pos := 0; pos < len(b); pos += 512 {
		be.PutUint32(b[pos:], 1)
	}
	be.PutUint32(b[4:], 8)
	be.PutUint32(b[8:], 0xaa200000)
	le.PutUint16(b[12:], 0x556e)
	if !d.releasedAnchor(h, b) || d.releasedAnchor(h, b[:512]) {
		t.Fatal("marker geometry")
	}
	for _, offset := range []int{0, 7, 8, 12, 13, 14, 511, 512, 1020, 1024, 1521, 3089, 3583} {
		b[offset] ^= 1
		if d.releasedAnchor(h, b) {
			t.Fatalf("accepted marker byte %d", offset)
		}
		b[offset] ^= 1
	}
	for _, offset := range []int{44, 48, 52, 56, 60, 64, 68, 307} {
		h[offset] ^= 1
		if d.releasedAnchor(h, b) {
			t.Fatalf("accepted header byte %d", offset)
		}
		h[offset] ^= 1
	}
	d.wideRelease = false
	if !d.releasedAnchor(h, b[:512]) || d.releasedAnchor(h, b) {
		t.Fatal("marker crossed profile")
	}
}

// Reproduce an unlink with separate commits for its changed name,
// zero links, cleared fork and final retirement.
func TestAliasSplitUnlink(t *testing.T) {
	const b = 4096
	ctx := t.Context()
	v, e := f.ReaderView("data", "alias", bytes.NewReader(nil), 128*b, nil)
	if e != nil {
		t.Fatal(e)
	}
	build := func(records ...u.Observation) *u.Index {
		t.Helper()
		idx, e := u.New(v.Descriptor(), records)
		if e != nil {
			t.Fatal(e)
		}
		return idx
	}
	d := &disk{geometry: geometry{id: "test", wideRelease: true, agblocks: 128, blocks: 128, ags: 1, agbits: 7, inobits: 3, block: b, sector: b, inodeSize: 512, inopb: 8},
		m: f.Member{ID: "data", Size: 128 * b, View: v}, groups: []ag{{filesOK: true, spaceOK: true, extents: []region{{64, 66}}}}, logHead: 90, cleanEndpoint: true}
	old := inode{number: 135, gen: 7, birth: 83, lsn: 10, mode: regular, format: extents, links: 1, size: 6119, count: 1, body: make([]byte, 16), forkBlocks: 2, releaseMapped: true}
	be.PutUint64(old.body[8:], 64<<21|2)
	renamed := old
	renamed.lsn = 30
	removed := renamed
	removed.lsn, removed.links = 40, 0
	empty := removed
	empty.lsn, empty.size, empty.count, empty.forkBlocks, empty.body = 50, 0, 0, 0, nil
	end := empty
	end.lsn, end.mode, end.gen = 60, 0, 8
	now := end
	now.body = make([]byte, 336)
	now.releaseMapped = false
	h := []inode{end, empty, removed, renamed, old}
	del := f.Link{Path: "d/plain", Visibility: f.Deleted, Parent: "131", Change: f.NameChange{Timeline: "xlog", Kind: f.LastUnlink, Observed: 30, Changed: 40}}
	initial := f.Link{Path: "d/former", Visibility: f.Deleted, Parent: "131", Change: f.NameChange{Timeline: "xlog", Kind: f.AliasRemoved, Observed: 20, Changed: 30}}
	a := newDataRelease(d)
	for _, stamp := range []uint64{10, 50, 60} {
		a.images[spaceImage{0, stamp}] = true
	}
	release := u.Observation{Span: f.Span{Offset: 64 * b, Length: 2 * b}, Kind: u.Released, At: u.Stamp{Timeline: "xlog/test", Order: 60}, Confirmed: true, Source: "log"}
	a.idx = build(release)
	s := scanner{d: d, splitChecked: true, splitSpace: a, links: map[uint64][]f.Link{135: {initial, del}}, hist: map[uint64][]inode{135: h}}
	s.usage, e = s.claims(ctx)
	if e != nil {
		t.Fatal(e)
	}
	check := func(label string, want bool) {
		t.Helper()
		p, ev, e := s.aliasUnlink(ctx, now, h)
		if e != nil || (ev != nil) != want || want && (p.lsn != 30 || ev.Check != "XFS linked versions") {
			t.Fatalf("%s: %+v %v", label, ev, e)
		}
	}
	check("confirmed", true)
	for _, v := range [][]f.Link{{del}, {initial}, {del, del, initial}, {initial, initial, del}} {
		s.links[135] = v
		check("missing or duplicate", false)
	}
	for _, change := range []func(*f.Link){
		func(l *f.Link) { l.Parent = "132" }, func(l *f.Link) { l.Change.Changed++ },
		func(l *f.Link) { l.Change.Observed = 9 }, func(l *f.Link) { l.Path = del.Path },
		func(l *f.Link) { l.Change.Timeline = "other" }, func(l *f.Link) { l.Proven = true },
	} {
		v := initial
		change(&v)
		s.links[135] = []f.Link{v, del}
		check("lineage", false)
	}
	s.links[135] = nil
	copy(now.body, old.body)
	check("exact residue", true)
	now.body[15] ^= 1
	check("wrong residue", false)
	clear(now.body)
	s.links[135] = []f.Link{initial, del}
	for _, change := range []func(*inode){
		func(v *inode) { v.gen++ }, func(v *inode) { v.birth++ }, func(v *inode) { v.lsn = 40 },
		func(v *inode) { v.size++ }, func(v *inode) { v.releaseMapped = false }, func(v *inode) { v.forkBlocks++ },
		func(v *inode) { v.links = 2 }, func(v *inode) { v.body = bytes.Clone(v.body); v.body[14] ^= 1 },
	} {
		h[3] = renamed
		change(&h[3])
		check("inconsistent preimage", false)
	}
	h[3] = renamed
	a.idx = build()
	check("no allocation proof", false)
	reuse := release
	reuse.Kind, reuse.At.Order = u.Claimed, 70
	a.idx = build(release, reuse)
	check("later claim", false)
	a.idx = build(release)
	check("restored", true)
	// A later link does not make a changed or incomplete first image
	// trustworthy. Two linked versions and the directory observations
	// are mandatory here even if there is physical residue.
	d.reflink = true
	first := old
	first.lsn, first.count, first.size, first.forkBlocks, first.body = 6, 0, 0, 0, nil
	h = append(h, first)
	a.earliest[0] = 10
	check("empty then occupied, no claim time", true)
	a.earliest[0] = 4
	check("missing allocation delta", false)
	claim := release
	claim.At.Order, claim.Kind = 10, u.Claimed
	a.idx = build(release, claim)
	check("empty then claim", true)
	a.idx = build(release, claim, claim)
	check("duplicate claim", false)
	a.idx = build(release, claim)
	for _, change := range []func(*inode){
		func(x *inode) { x.birth++ }, func(x *inode) { x.gen++ },
		func(x *inode) { x.lsn = 10 }, func(x *inode) { x.size = 1 },
		func(x *inode) { x.releaseMapped = false }, func(x *inode) { x.forkBlocks++ },
		func(x *inode) { x.attributeCount++ }, func(x *inode) { x.coreOnly = true },
	} {
		h[5] = first
		change(&h[5])
		check("empty image not corroborated", false)
	}
	h[5] = first
	s.links[135] = nil
	copy(now.body, old.body)
	check("missing independent rename", false)
	clear(now.body)
	s.links[135] = []f.Link{initial, del}
	a.earliest[0] = 0
	check("missing earliest image", false)
	a.earliest[0] = 11
	check("later earliest image", false)
	a.earliest[0] = 10
	d.reflink = false
	check("unconfirmed profile", false)

	d.reflink = true
	a.earliest[0] = 4
	check("restored chain", true)
	repeated := empty
	repeated.lsn = 55
	h = append([]inode{end, repeated}, h[1:]...)
	a.images[spaceImage{0, 55}] = true
	for _, at := range []uint64{50, 55, 60} {
		freed := release
		freed.At.Order = at
		a.idx = build(claim, freed)
		check("empty seen twice", true)
		foreign := claim
		foreign.At.Order = 53
		a.idx = build(claim, freed, foreign)
		check("intervening claim", false)
		a.idx = build(claim, freed, freed)
		check("duplicate release", false)
	}
	a.idx = build(claim, release)
	for _, change := range []func(*inode){
		func(x *inode) { x.lsn = 50 }, func(x *inode) { x.lsn = 60 },
		func(x *inode) { x.gen++ }, func(x *inode) { x.birth++ }, func(x *inode) { x.number++ },
		func(x *inode) { x.links++ }, func(x *inode) { x.coreOnly = true }, func(x *inode) { x.realtime = true },
		func(x *inode) { x.forkBlocks++ }, func(x *inode) { x.count++ }, func(x *inode) { x.size++ },
		func(x *inode) { x.mode = 0 }, func(x *inode) { x.body = []byte{1} }, func(x *inode) { x.attributeCount = 1 },
	} {
		h[1] = repeated
		change(&h[1])
		check("conflicting clear", false)
	}
	h[1] = repeated
	check("unchanged original", true)
	if len(h) != 7 || h[1].lsn != 55 || h[2].lsn != 50 {
		t.Fatal("edited history")
	}
}
