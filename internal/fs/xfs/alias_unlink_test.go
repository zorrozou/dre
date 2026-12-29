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
}
