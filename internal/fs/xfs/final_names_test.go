package xfs

import (
	"bytes"
	"maps"
	"testing"
)

func TestRetiredShortDirectory(t *testing.T) {
	const stamp = uint64(1<<32 + 27)
	d := &disk{geometry: geometry{ftype: true, root: 32}, logHead: stamp + 1}
	s := scanner{d: d, hist: make(map[uint64][]inode)}
	// Two directory entries for one object, not two competing owners.
	body := []byte{2, 0, 0, 0, 0, 32, 1, 0, 96, 'a', 1, 0, 0, 0, 36, 1, 0, 112, 'b', 1, 0, 0, 0, 36}
	v := inode{number: 35, lsn: stamp, mode: directory, format: local, gen: 2, birth: 918, links: 2, size: int64(len(body)), body: body}
	s.hist[35] = []inode{v}
	_, names, err := s.retirementImage(t.Context(), 35, stamp)
	if err != nil || !maps.Equal(names, map[string]uint64{"a": 36, "b": 36}) || uniqueAlias(names, 36) != "" {
		t.Fatal("two names", names)
	}
	delete(names, "a")
	if uniqueAlias(names, 36) != "b" || uniqueAlias(names, 37) != "" {
		t.Fatal("unique name", names)
	}
	_, fresh, err := s.retirementImage(t.Context(), 35, stamp)
	if err != nil || len(fresh) != 2 {
		t.Fatal("mutation leaked into later comparison")
	}
	for i, mutate := range []func(*inode){
		func(v *inode) { v.number++ }, func(v *inode) { v.mode = regular },
		func(v *inode) { v.format = extents }, func(v *inode) { v.gen = 0 },
		func(v *inode) { v.links = 0 }, func(v *inode) { v.birth = 0 },
		func(v *inode) { v.lsn-- }, func(v *inode) { v.size++ },
		func(v *inode) { v.body[5] = 31 }, func(v *inode) { v.body[18] = 'a' },
		func(v *inode) { v.body[10] = 2 }, func(v *inode) { v.body[9] = '/' },
		func(v *inode) { v.body[9] = 0 }, func(v *inode) { v.body[9] = '.' },
		func(v *inode) { v.body[14] = 32 }, func(v *inode) { v.body[14] = 35 },
		func(v *inode) { v.body[14] = 0 }, func(v *inode) { v.body[17] = 96 },
	} {
		x := v
		x.body = bytes.Clone(v.body)
		mutate(&x)
		s.hist[35] = []inode{x}
		if _, rejected, err := s.retirementImage(t.Context(), 35, stamp); err != nil || rejected != nil {
			t.Errorf("accepted conflicting image %d", i)
		}
	}
	s.hist[35] = []inode{v, v}
	if _, rejected, err := s.retirementImage(t.Context(), 35, stamp); err != nil || rejected != nil {
		t.Fatal("ambiguous commit")
	}
	s.hist[35] = []inode{v}
	d.logHead = stamp
	if _, rejected, err := s.retirementImage(t.Context(), 35, stamp); err != nil || rejected != nil {
		t.Fatal("past log end")
	}
}

func TestLinkedCreationProof(t *testing.T) {
	initial := inode{number: 18, gen: 4, birth: 1, lsn: 1, mode: regular, format: extents, links: 1, releaseMapped: true}
	linked := initial
	linked.lsn, linked.size, linked.count, linked.forkBlocks, linked.body = 2, 100, 1, 1, make([]byte, 16)
	next := linked
	next.lsn = 3
	h := []inode{next, linked, initial}
	if a, at := linkedCreation(h); at != 1 || len(a) != 2 || a[1].lsn != 2 {
		t.Fatal("matching creation")
	}
	for i, edit := range []func(*inode){
		func(x *inode) { x.coreOnly = true }, func(x *inode) { x.attributeCount++ },
		func(x *inode) { x.attr = &attributeFork{} }, func(x *inode) { x.links++ },
		func(x *inode) { x.gen++ }, func(x *inode) { x.birth++ }, func(x *inode) { x.size++ },
		func(x *inode) { x.count++ }, func(x *inode) { x.number++ }, func(x *inode) { x.lsn++ },
		func(x *inode) { x.releaseMapped = false }, func(x *inode) { x.forkBlocks++ },
	} {
		h[2] = initial
		edit(&h[2])
		if a, at := linkedCreation(h); at != 0 || len(a) != 3 {
			t.Fatalf("unexpected initial record %d", i)
		}
	}
}

func TestRetirementAttributeBoundary(t *testing.T) {
	if !emptyRetirementAttr(nil) || !emptyRetirementAttr(&attributeFork{format: extents, raw: make([]byte, 144)}) {
		t.Fatal("empty reserved area")
	}
	for _, v := range []*attributeFork{
		{format: extents}, {format: local, raw: make([]byte, 64)},
		{format: extents, count: 1, raw: make([]byte, 64)},
		{format: extents, raw: []byte{0, 0, 1, 0}},
	} {
		if emptyRetirementAttr(v) {
			t.Fatal("unconfirmed attribute area")
		}
	}
}
