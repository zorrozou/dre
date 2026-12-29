package xfs

import (
	"bytes"
	"context"
	"errors"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

func TestSplitUnlink(t *testing.T) {
	const b = 4096
	ctx := t.Context()
	v, err := f.ReaderView("data", "image", bytes.NewReader(nil), 128*b, nil)
	if err != nil {
		t.Fatal(err)
	}
	ix := func(items ...u.Observation) *u.Index {
		t.Helper()
		index, e := u.New(v.Descriptor(), items)
		if e != nil {
			t.Fatal(e)
		}
		return index
	}
	w := f.Span{Offset: 64 * b, Length: 2 * b}
	release := u.Observation{Span: w, Kind: u.Released, Source: "ag", Confirmed: true, At: u.Stamp{Timeline: "xlog/check", Order: 30}}
	setup := func() (*scanner, inode, []inode) {
		t.Helper()
		old := inode{number: 157, gen: 80, birth: 99, lsn: 10, mode: regular, format: extents, links: 1, size: b + 11, count: 1, body: make([]byte, 16), releaseMapped: true}
		be.PutUint64(old.body[8:], 64<<21|2)
		unlinked := old
		unlinked.body = bytes.Clone(old.body)
		unlinked.lsn, unlinked.links = 20, 0
		empty := unlinked
		empty.size, empty.count, empty.body, empty.lsn = 0, 0, nil, 30
		last := empty
		last.mode, last.gen, last.lsn = 0, 81, 40
		h := []inode{last, empty, unlinked, old}
		d := &disk{geometry: geometry{id: "check", plainRelease: true, ags: 1, agblocks: 128, blocks: 128, inodeSize: 512, block: b, sector: 512, agbits: 7, inobits: 3, inopb: 8}, groups: []ag{{filesOK: true, spaceOK: true, extents: []region{{64, 66}}}}, m: f.Member{ID: "data", Size: 128 * b, View: v}, cleanEndpoint: true, logHead: 50, releases: newReleaseIndex()}
		d.releases.complete = true
		a := newDataRelease(d)
		a.idx = ix(release)
		for _, lsn := range []uint64{10, 30, 40} {
			a.images[spaceImage{0, lsn}] = true
		}
		d.releases.data = a
		s := &scanner{d: d, hist: map[uint64][]inode{157: h}}
		var e error
		if s.usage, e = s.claims(ctx); e != nil {
			t.Fatal(e)
		}
		return s, last, h
	}
	t.Run("empty inode before allocation", func(t *testing.T) {
		s, n, h := setup()
		h[3].forkBlocks = 2
		init := h[3]
		init.lsn, init.size, init.count, init.forkBlocks, init.body = 5, 0, 0, 0, nil
		h = append(h, init)
		s.hist[n.number] = h
		claim := release
		claim.Kind = u.Claimed
		claim.At.Order = 10
		s.d.releases.data.idx = ix(release, claim)
		if _, finding, e := s.splitUnlink(ctx, n, h); e != nil || finding == nil || finding.Check != "XFS staged unlink" {
			t.Fatal(finding, e)
		}
		for i, edit := range []func([]inode){
			func(h []inode) { h[4].birth++ },
			func(h []inode) { h[4].links = 0 },
			func(h []inode) { h[4].forkBlocks = 1 },
			func(h []inode) { h[4].size++ },
			func(h []inode) { h[4].lsn = h[3].lsn },
			func(h []inode) { h[3].forkBlocks = 1 },
		} {
			copy := append([]inode(nil), h...)
			edit(copy)
			if _, finding, e := s.splitUnlink(ctx, n, copy); e != nil || finding != nil {
				t.Fatal(i, finding, e)
			}
		}
		s.d.releases.data.idx = ix(release)
		if _, finding, e := s.splitUnlink(ctx, n, h); e != nil || finding != nil {
			t.Fatal(finding, e)
		}
	})
	t.Run("checkpointed core only", func(t *testing.T) {
		fixture := func() (*scanner, inode, []inode) {
			t.Helper()
			s, now, h := setup()
			h[3].forkBlocks = 2
			h[2].forkBlocks = 2
			h[2].releaseMapped = false
			h[2].coreOnly = true
			h[2].body = nil
			now.body = make([]byte, 336)
			copy(now.body, h[3].body)
			var err error
			s.usage, err = s.claims(ctx)
			if err != nil {
				t.Fatal(err)
			}
			return s, now, h
		}
		s, n, row := fixture()
		if _, finding, e := s.splitUnlink(ctx, n, row); e != nil || finding == nil || finding.Check != "XFS checkpointed unlink" {
			t.Fatal(finding, e)
		}
		for i, edit := range []func(*scanner, *inode, []inode){
			func(_ *scanner, n *inode, _ []inode) { n.body = nil },
			func(_ *scanner, n *inode, _ []inode) { n.body[13] ^= 1 },
			func(_ *scanner, n *inode, _ []inode) { n.body[31] = 1 },
			func(_ *scanner, _ *inode, h []inode) { h[2].coreOnly = false },
			func(_ *scanner, _ *inode, h []inode) { h[2].forkBlocks++ },
			func(_ *scanner, _ *inode, h []inode) { h[3].releaseMapped = false },
			func(_ *scanner, _ *inode, h []inode) { h[2].body = []byte{1} },
			func(s *scanner, _ *inode, _ []inode) { s.d.releases.data.idx = ix() },
			func(s *scanner, _ *inode, _ []inode) { s.usage = ix() },
		} {
			s, n, row := fixture()
			edit(s, &n, row)
			if _, finding, e := s.splitUnlink(ctx, n, row); e != nil || finding != nil {
				t.Fatal(i, finding, e)
			}
		}
	})
	s, now, h := setup()
	if _, ok := previous(now, h); ok {
		t.Fatal("accepted truncated intermediate as linked")
	}
	for _, seq := range []uint64{30, 40} {
		event := release
		event.At.Order = seq
		s.d.releases.data.idx = ix(event)
		old, proof, e := s.splitUnlink(ctx, now, h)
		if e != nil || proof == nil || proof.Check != "XFS split unlink" || old.lsn != 10 || old.size != b+11 || !bytes.Equal(old.body, h[3].body) {
			t.Fatal(old, proof, e)
		}
	}
	for name, mutate := range map[string]func(*scanner, *inode, []inode){
		"active tail":             func(s *scanner, _ *inode, _ []inode) { s.d.activeTail = 1 },
		"unfinished":              func(s *scanner, _ *inode, _ []inode) { s.d.cleanEndpoint = false },
		"different layout":        func(s *scanner, _ *inode, _ []inode) { s.d.plainRelease = false },
		"incomplete chain":        func(s *scanner, _ *inode, _ []inode) { s.d.releases.complete = false },
		"untrusted anchor":        func(s *scanner, _ *inode, _ []inode) { s.d.releases.invalid = true },
		"different identity":      func(_ *scanner, n *inode, _ []inode) { n.birth++ },
		"old generation":          func(_ *scanner, _ *inode, h []inode) { h[2].gen++ },
		"lost home":               func(_ *scanner, _ *inode, h []inode) { h[1].releaseMapped = false },
		"competing links":         func(_ *scanner, _ *inode, h []inode) { h[3].links++ },
		"no unlink":               func(_ *scanner, _ *inode, h []inode) { h[2].links = 1 },
		"out of order":            func(_ *scanner, _ *inode, h []inode) { h[2].lsn = h[1].lsn },
		"empty step still mapped": func(_ *scanner, _ *inode, h []inode) { h[1].count = 1 },
		"truncated":               func(_ *scanner, _ *inode, h []inode) { h[2].size-- },
		"relocated":               func(_ *scanner, _ *inode, h []inode) { h[2].body[12] ^= 1 },
		"unwritten":               func(_ *scanner, _ *inode, h []inode) { h[2].body[0] = 128; h[3].body[0] = 128 },
		"other population":        func(_ *scanner, _ *inode, h []inode) { h[1].number++ },
		"stale endpoint":          func(s *scanner, _ *inode, _ []inode) { s.d.logHead = 40 },
		"metadata":                func(s *scanner, _ *inode, _ []inode) { s.d.groups[0].system = []region{{65, 66}} },
		"last block occupied":     func(s *scanner, _ *inode, _ []inode) { s.d.groups[0].extents[0].end = 65 },
		"missing allocation":      func(s *scanner, _ *inode, _ []inode) { s.d.releases.data.idx = ix() },
		"wrong commit":            func(s *scanner, _ *inode, _ []inode) { r := release; r.At.Order--; s.d.releases.data.idx = ix(r) },
		"missing claim":           func(s *scanner, _ *inode, _ []inode) { s.usage = ix() },
		"other owner beyond EOF": func(s *scanner, _ *inode, h []inode) {
			a := u.Observation{Kind: u.Claimed, Confirmed: true, At: logged(h[3]), Source: "fork", Owner: owner(h[3]), Span: w}
			b := a
			b.At = logged(h[2])
			c := b
			c.Owner = "other"
			c.Span = f.Span{Offset: w.End() - 1, Length: 1}
			s.usage = ix(a, b, c)
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, now, h := setup()
			mutate(s, &now, h)
			if _, proof, e := s.splitUnlink(ctx, now, h); proof != nil || e != nil {
				t.Fatal(proof, e)
			}
		})
	}
	for _, history := range [][]inode{h[:3], append(h, h[3])} {
		if _, proof, e := s.splitUnlink(ctx, now, history); proof != nil || e != nil {
			t.Fatal(proof, e)
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, e := s.splitUnlink(cancelled, now, h); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
