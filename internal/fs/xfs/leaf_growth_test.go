package xfs

import (
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/names"
)

const growthLSN = 1<<32 | 7

func testLeafGrowth() (*scanner, names.Path, []inode, []leafImage) {
	const old = growthLSN
	s := &scanner{d: &disk{geometry: geometry{root: 1, ftype: true}, logHead: old + 100}}
	// A compact parent with one byte-exact, non-UTF-8 component.
	b := []byte{1, 0, 0, 0, 0, 1, 2, 0, 96, 'n', 255, 1, 0, 0, 0, 6}
	dir := inode{number: 3, mode: directory, gen: 31, birth: 51, links: 2, lsn: old, format: local, size: int64(len(b)), body: b}
	next := dir
	next.lsn++
	next.format = extents
	h := []inode{next, dir}
	s.hist = map[uint64][]inode{3: h, 6: {
		{number: 6, gen: 20, birth: 50, lsn: old + 6},
		{number: 6, gen: 19, birth: 50, lsn: old + 5, mode: regular},
		{number: 6, gen: 19, birth: 50, lsn: old + 4, mode: regular},
		{number: 6, gen: 19, birth: 50, lsn: old + 3, mode: regular, links: 1},
		{number: 6, gen: 19, birth: 50, lsn: old, mode: regular, links: 1},
	}}
	prefix, _ := (names.Path{}).Child("p")
	p, _ := prefix.Child("n\xff")
	s.links = map[uint64][]f.Link{6: {f.Named(f.Link{Parent: "3", Visibility: f.Deleted, Reason: "compact"}, p)}}
	return s, prefix, h, []leafImage{testLeafImage(old+1, map[string]uint64{"n\xff": 6, "y": 9})}
}

func TestLeafGrowth(t *testing.T) {
	s, p, h, views := testLeafGrowth()
	small, err := s.leafOrigins(t.Context(), h[0], p, h, views)
	if err != nil || small["n\xff"] != 6 {
		t.Fatal(small, err)
	}
	w := leafRetirement{parent: 3, initial: "n\xff", before: growthLSN + 2, changed: growthLSN + 3, unlinked: growthLSN + 4}
	link := s.links[6][0]
	origin, ok := s.leafOriginFor(6, s.hist[6], w)
	if !ok || !origin.matches(link) || link.Original.Encoding != names.Bytes {
		t.Fatal(origin, link)
	}
	hint := link
	hint.Reason = "leaf"
	s.leafHints = map[uint64][]f.Link{6: {hint}}
	merged := s.appendLeafHints([]f.Link{link}, 6)
	if len(merged) != 1 || merged[0].Proven || merged[0].Original != link.Original || merged[0].Reason == link.Reason || s.links[6][0] != link {
		t.Fatal(merged)
	}
	for i, edit := range []func(*f.Link){
		func(v *f.Link) { v.Proven = true }, func(v *f.Link) { v.Parent = "4" },
		func(v *f.Link) { v.Original.Hex = "00" }, func(v *f.Link) { v.Path = "p/x" },
		func(v *f.Link) { v.Visibility = f.Visible }, func(v *f.Link) { v.Change.Timeline = "xlog" },
	} {
		changed := link
		edit(&changed)
		s.links[6] = []f.Link{changed}
		if _, ok := s.leafOriginFor(6, s.hist[6], w); ok {
			t.Fatal(i)
		}
	}
	s.links[6] = []f.Link{link, link}
	if _, ok := s.leafOriginFor(6, s.hist[6], w); ok {
		t.Fatal("competing names")
	}
	s.links[6] = []f.Link{link}
	for _, v := range []leafRetirement{{}, {parent: 4, initial: w.initial, before: w.before}, {parent: 3, initial: "n", before: w.before}, {parent: 3, initial: w.initial, before: growthLSN}} {
		if _, ok := s.leafOriginFor(6, s.hist[6], v); ok {
			t.Fatal(v)
		}
	}
	// A second independent origin for the same number vetoes both.
	if _, err = s.leafOrigins(t.Context(), h[0], p, h, views); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.leafOriginFor(6, s.hist[6], w); ok {
		t.Fatal("duplicate origin")
	}
}

func TestLeafGrowthReject(t *testing.T) {
	for i, edit := range []func(*scanner, []inode, []leafImage){
		func(_ *scanner, h []inode, _ []leafImage) { h[1].birth++ },
		func(_ *scanner, h []inode, _ []leafImage) { h[1].gen++ },
		func(_ *scanner, h []inode, _ []leafImage) { h[1].mode = regular },
		func(_ *scanner, h []inode, _ []leafImage) { h[1].body[5] = 2 },
		func(_ *scanner, h []inode, _ []leafImage) { h[1].lsn++ },
		func(_ *scanner, h []inode, _ []leafImage) { h[1].realtime = true },
		func(_ *scanner, _ []inode, v []leafImage) { v[0].stamp++ },
		func(_ *scanner, _ []inode, v []leafImage) { v[0].first["n\xff"] = 12 },
		func(_ *scanner, _ []inode, v []leafImage) { v[0].first["y"] = 6 },
		func(s *scanner, _ []inode, _ []leafImage) { s.hist[6][4].birth++ },
		func(s *scanner, _ []inode, _ []leafImage) { s.hist[6][3].gen++ },
		func(s *scanner, _ []inode, _ []leafImage) { s.hist[6][4].links = 0 },
		func(s *scanner, _ []inode, _ []leafImage) { s.growthCost = 8 << 20 },
	} {
		s, p, h, v := testLeafGrowth()
		edit(s, h, v)
		_, err := s.leafOrigins(t.Context(), h[0], p, h, v)
		if err != nil || s.grown[6].parent != 0 {
			t.Fatal(i, err)
		}
		if s.growthCost > 8<<20 && (!s.growthStopped || len(s.issues) != 1) {
			t.Fatal("budget")
		}
	}
}
