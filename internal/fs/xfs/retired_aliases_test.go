package xfs

import (
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func retiredAliasesExample() (inode, []inode, []f.Link) {
	now, h := sharedRetirementExample()
	first := h[4]
	first.lsn, first.links = 1, 3
	h = h[:3:3]
	for i, n := range []uint32{1, 2, 3, 3} {
		v := first
		v.links, v.lsn, v.linkedCore, v.releaseMapped, v.body = n, 20-uint64(i)*3, true, false, nil
		h = append(h, v)
	}
	h = append(h, first)
	var links []f.Link
	for i, name := range []string{"renamed", "copy", "second", "first"} {
		event := f.NameChange{Timeline: "xlog", Kind: f.AliasRemoved, Changed: h[i+2].lsn, Observed: h[i+3].lsn}
		if i == 0 {
			event.Kind = f.LastUnlink
		}
		if i == 3 {
			event.Observed = 3
		}
		links = append(links, f.Link{Parent: "131", Path: "dir/" + name, Visibility: f.Deleted, Change: event})
	}
	return now, h, links
}

func TestRetiredAliasNames(t *testing.T) {
	now, h, links := retiredAliasesExample()
	if !retirementPrefix(now, h, 60) || !retiredAliasNames(h, links) {
		t.Fatal("rename, two aliases and last link")
	}
	for i, change := range []func([]inode, []f.Link){
		func(h []inode, l []f.Link) { h[4].links-- },
		func(h []inode, l []f.Link) { h[5].links++ },
		func(h []inode, l []f.Link) { h[6].links-- },
		func(h []inode, l []f.Link) { h[4].linkedCore = false },
		func(h []inode, l []f.Link) { h[6].body = []byte{0} },
		func(h []inode, l []f.Link) { h[6].forkBlocks++ },
		func(h []inode, l []f.Link) { h[3].gen++ },
		func(h []inode, l []f.Link) { h[3].coreOnly = true },
		func(h []inode, l []f.Link) { h[4].lsn = h[5].lsn },
		func(h []inode, l []f.Link) { l[2].Change.Kind = f.LastUnlink },
		func(h []inode, l []f.Link) { l[0].Change.Kind = f.AliasRemoved },
		func(h []inode, l []f.Link) { l[0].Change.Observed-- },
		func(h []inode, l []f.Link) { l[0].Change.Changed++ },
		func(h []inode, l []f.Link) { l[1].Path = l[2].Path },
		func(h []inode, l []f.Link) { l[1].Visibility = f.Visible },
		func(h []inode, l []f.Link) { l[1].Change.Timeline = "other" },
		func(h []inode, l []f.Link) { l[1].Parent = "another" },
		func(h []inode, l []f.Link) { l[1].Proven = true },
		func(h []inode, l []f.Link) { l[2].Change.Observed = l[2].Change.Changed },
		func(h []inode, l []f.Link) { l[3].Change.Observed = 0 },
		func(h []inode, l []f.Link) { l[3].Change.Changed = l[2].Change.Changed },
	} {
		_, v, names := retiredAliasesExample()
		change(v, names)
		if retirementPrefix(now, v, 60) && retiredAliasNames(v, names) {
			t.Fatal("conflicting linked history", i)
		}
	}
	for i := range links {
		copy := append([]f.Link(nil), links[:i]...)
		copy = append(copy, links[i+1:]...)
		if retiredAliasNames(h, copy) {
			t.Fatal("missing", i)
		}
	}
	links[0], links[3] = links[3], links[0]
	if !retiredAliasNames(h, links) {
		t.Fatal("display order is irrelevant")
	}
}

func TestLinkedCoreHeader(t *testing.T) {
	_, h, _ := retiredAliasesExample()
	v := h[3]
	buf := make([]byte, 56)
	le.PutUint32(buf[4:], 1)
	le.PutUint64(buf[40:], 128)
	le.PutUint32(buf[48:], 32)
	le.PutUint32(buf[52:], 7*512)
	pos := int64(135 * 512)
	if !linkedCoreItem(buf, 2, pos, v) || linkedCoreItem(buf, 3, pos, v) || linkedCoreItem(buf, 2, pos+512, v) {
		t.Fatal("slot identity")
	}
	if a, b := releasedItem(buf, 2, pos, v); a || b {
		t.Fatal("linked core passed as unlink")
	}
	for _, i := range []int{4, 8, 10, 40, 48, 52} {
		buf[i] ^= 1
		if linkedCoreItem(buf, 2, pos, v) {
			t.Fatal(i)
		}
		buf[i] ^= 1
	}
}

func TestAmbiguousFinalCore(t *testing.T) {
	now, h, links := retiredAliasesExample()
	h[2].links, h[2].coreOnly, h[2].linkedCore = 1, false, true
	links[0].Change.Kind = f.AliasRemoved
	if _, ok := previous(now, h); !ok {
		t.Fatal("expected legacy mapping")
	}
	d := &disk{geometry: geometry{aliasRelease: true, reflink: true, agblocks: 512, block: 4096, inodeSize: 512}, cleanEndpoint: true}
	dir := inode{mode: directory, format: local, lsn: h[2].lsn, number: 131, size: 6, body: []byte{0, 0, 0, 0, 0, 128}}
	s := scanner{d: d, hist: map[uint64][]inode{131: {dir}}}
	if !s.ambiguousFinalCore(h, links) {
		t.Fatal("disappeared with one link")
	}
	dir.body = []byte{1, 0, 0, 0, 0, 128, 1, 0, 96, 'y', 0, 0, 0, 135}
	dir.size = int64(len(dir.body))
	s.hist[131][0] = dir
	if s.ambiguousFinalCore(h, links) {
		t.Fatal("same-parent rename")
	}
	dir.body[13]++
	if !s.ambiguousFinalCore(h, links) {
		t.Fatal("unrelated name")
	}
	s.hist[131][0].size--
	if !s.ambiguousFinalCore(h, links) {
		t.Fatal("truncated shortform")
	}
	links[0].Change.Changed++
	if s.ambiguousFinalCore(h, links) {
		t.Fatal("different commit")
	}
}

func TestRetiredParentCounts(t *testing.T) {
	_, h, links := retiredAliasesExample()
	s := scanner{d: &disk{}, hist: map[uint64][]inode{}}
	for i, names := range []string{"", "a", "ac", "acb", "rcb"} {
		event := links[min(i, 3)].Change
		stamp := event.Changed
		if i == 4 {
			stamp = event.Observed
		}
		payload := []byte{byte(len(names)), 0, 0, 0, 0, 128}
		for j, v := range names {
			payload = append(payload, 1, 0, byte(96+j*16), byte(v), 0, 0, 0, 135)
		}
		s.hist[131] = append(s.hist[131], inode{mode: directory, format: local, lsn: stamp, number: 131, links: 2, size: int64(len(payload)), body: payload})
	}
	if !s.verifyAliasCounts(h, links) {
		t.Fatal("replacement and three removals")
	}
	d := s.hist[131]
	d[3].body[9] = 'r'
	if s.verifyAliasCounts(h, links) {
		t.Fatal("old name retained")
	}
	d[3].body[9] = 'a'
	d[3].body[13]++
	if s.verifyAliasCounts(h, links) {
		t.Fatal("replacement for another inode")
	}
	d[3].body[13]--
	d[2].body[9] = 'x'
	if s.verifyAliasCounts(h, links) {
		t.Fatal("unrelated replacement during removal")
	}
}
