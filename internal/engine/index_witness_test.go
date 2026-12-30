package engine

import (
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func indexWitness() *c.DirectoryReport {
	const size = 1024
	page := func(offset int64, owner, kind string) c.DirectoryPage {
		return c.DirectoryPage{Span: c.Span{Offset: offset * size, Length: size}, Owner: owner, Generation: "7", Kind: kind, State: "active", Checksum: "passed"}
	}
	pages := []c.DirectoryPage{page(0, "11", "index-root"), page(1, "11", "leaf"), page(2, "11", "leaf"), page(3, "15", "root"), page(4, "16", "root"), page(5, "11", "journal"), page(6, "11", "journal")}
	pages[0].Parent = "2"
	var entries []c.DirectoryEntry
	for i := 0; i < 2; i++ {
		child, old := &pages[3+i], &pages[5+i]
		child.Parent, child.State = "11", "released"
		old.Journal = &c.DirectoryJournal{HomePage: 1 + i, LogBlock: uint32(10 + i), Sequence: 0, ReleaseSequence: 1, AfterOffset: int64(7+i) * size, Index: &c.DirectoryIndexProof{
			RootPage: 0, RootOffset: 9 * size, RootSequence: ^uint32(0), RootLogBlock: 3, LogicalLeaf: uint32(1 + i), LeafCount: 2,
		}}
		entries = append(entries, c.DirectoryEntry{Page: 5 + i, Offset: old.Offset, Object: child.Owner, Kind: "directory", Evidence: "journal", Target: "deleted", NameHex: []string{"61", "62"}[i], Display: []string{"a", "b"}[i], Release: &c.DirectoryRelease{RootPage: 3 + i, BeforeRecord: int64(10+i) * size, AfterRecord: int64(12+i) * size}})
	}
	return &c.DirectoryReport{Status: "completed", Volume: "disk", BlockSize: size, Probe: c.Probe{Matched: true, VolumeID: "disk", BlockSize: size}, Pages: pages, Entries: entries}
}

func TestDirectoryIndexWitness(t *testing.T) {
	view, opts := c.Span{Length: 16 * 1024}, f.DirectoryOptions{Limit: 9}
	check := func(r *c.DirectoryReport) bool { return validDirectoryReport(r, view, opts, true) }
	if !check(indexWitness()) {
		t.Fatal("two leaves under one root across wrap")
	}
	for i, change := range []func(*c.DirectoryReport, *c.DirectoryJournal, *c.DirectoryIndexProof){
		func(_ *c.DirectoryReport, j *c.DirectoryJournal, _ *c.DirectoryIndexProof) { j.Index = nil },
		func(_ *c.DirectoryReport, _ *c.DirectoryJournal, p *c.DirectoryIndexProof) { p.LogicalLeaf = 0 },
		func(_ *c.DirectoryReport, _ *c.DirectoryJournal, p *c.DirectoryIndexProof) { p.LogicalLeaf = 1 },
		func(_ *c.DirectoryReport, _ *c.DirectoryJournal, p *c.DirectoryIndexProof) { p.LeafCount = 1 },
		func(_ *c.DirectoryReport, _ *c.DirectoryJournal, p *c.DirectoryIndexProof) { p.RootPage = -1 },
		func(_ *c.DirectoryReport, _ *c.DirectoryJournal, p *c.DirectoryIndexProof) { p.RootPage = 1 },
		func(_ *c.DirectoryReport, _ *c.DirectoryJournal, p *c.DirectoryIndexProof) { p.RootPage = 6 },
		func(_ *c.DirectoryReport, _ *c.DirectoryJournal, p *c.DirectoryIndexProof) { p.RootLogBlock++ },
		func(_ *c.DirectoryReport, _ *c.DirectoryJournal, p *c.DirectoryIndexProof) { p.RootSequence-- },
		func(r *c.DirectoryReport, _ *c.DirectoryJournal, _ *c.DirectoryIndexProof) { r.Pages[0].Owner = "3" },
		func(r *c.DirectoryReport, _ *c.DirectoryJournal, _ *c.DirectoryIndexProof) {
			r.Pages[0].State = "released"
		},
		func(r *c.DirectoryReport, _ *c.DirectoryJournal, _ *c.DirectoryIndexProof) { r.Pages[0].Kind = "root" },
		func(r *c.DirectoryReport, _ *c.DirectoryJournal, _ *c.DirectoryIndexProof) {
			r.Pages[0].Generation = "2"
		},
		func(r *c.DirectoryReport, _ *c.DirectoryJournal, _ *c.DirectoryIndexProof) {
			r.Pages[0].Checksum = "unavailable"
		},
		func(r *c.DirectoryReport, _ *c.DirectoryJournal, _ *c.DirectoryIndexProof) { r.Pages[2].Parent = "2" },
		func(r *c.DirectoryReport, _ *c.DirectoryJournal, _ *c.DirectoryIndexProof) { r.Pages[2].Kind = "root" },
		func(r *c.DirectoryReport, _ *c.DirectoryJournal, p *c.DirectoryIndexProof) {
			p.LeafCount = 3
			r.Pages[5].Journal.Index.LeafCount = 3
		},
	} {
		r := indexWitness()
		j := r.Pages[6].Journal
		change(r, j, j.Index)
		if check(r) {
			t.Fatal("inconsistent directory index", i)
		}
	}
	for _, at := range []int64{-1, 0, 1024, 3072, 5120, 7168, 9217, 10240, 12288, 16384} {
		r := indexWitness()
		for _, v := range r.Pages[5:] {
			v.Journal.Index.RootOffset = at
		}
		if check(r) {
			t.Fatal("root copy conflicts at", at)
		}
	}
}

// The old leaf has sequence zero. Its layout can predate the counter
// wrap, while its removal and the end of the scan occur afterwards.
func TestDirectoryIndexEmptyCommits(t *testing.T) {
	check := func(r *c.DirectoryReport) bool {
		return validDirectoryReport(r, c.Span{Length: 16 * 1024}, f.DirectoryOptions{Limit: 9}, true)
	}
	setup := func() *c.DirectoryReport {
		r := indexWitness()
		for _, v := range r.Pages[5:] {
			j := v.Journal
			j.Index.EmptyBefore = 4
			j.Index.RootSequence = j.Sequence - 5
			j.VerifiedBetween = 8
			j.ReleaseSequence = j.Sequence + 9
			j.Index.EmptyTail = 4
		}
		return r
	}
	if !check(setup()) {
		t.Fatal("sixteen verified empty transactions")
	}
	for i, change := range []func(*c.DirectoryJournal){
		func(j *c.DirectoryJournal) { j.Index.EmptyTail++ },
		func(j *c.DirectoryJournal) { j.Index.EmptyBefore-- },
		func(j *c.DirectoryJournal) { j.VerifiedBetween-- },
		func(j *c.DirectoryJournal) { j.Index.EmptyBefore = ^uint32(0); j.Index.RootSequence = j.Sequence },
		func(j *c.DirectoryJournal) { j.Index.EmptyTail = ^uint32(0) },
	} {
		r := setup()
		for _, v := range r.Pages[5:] {
			change(v.Journal)
		}
		if check(r) {
			t.Fatal("invalid window", i)
		}
	}
	r := setup()
	x := r.Pages[6].Journal
	x.ReleaseSequence--
	x.VerifiedBetween--
	if !x.ValidInterval() || check(r) {
		t.Fatal("individually valid leaves carry different release sequences")
	}
}
