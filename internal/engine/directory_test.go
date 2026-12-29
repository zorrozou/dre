package engine

import (
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestDirectoryWitnesses(t *testing.T) {
	opts := f.DirectoryOptions{Limit: 4}
	view := c.Span{Length: 256}
	good := func() *c.DirectoryReport {
		return &c.DirectoryReport{
			Status: "completed", Volume: "disk", BlockSize: 16, Probe: c.Probe{Matched: true, VolumeID: "disk", BlockSize: 16},
			Pages: []c.DirectoryPage{
				{Span: c.Span{Length: 16}, Owner: "2", Generation: "5", Parent: "2", Kind: "root", State: "active", Checksum: "passed"},
				{Span: c.Span{Offset: 16, Length: 16}, Owner: "4", Generation: "6", Parent: "2", Kind: "root", State: "released", Checksum: "passed"},
				{Span: c.Span{Offset: 32, Length: 16}, Owner: "2", Generation: "5", Kind: "journal", State: "active", Checksum: "passed",
					Journal: &c.DirectoryJournal{HomePage: 0, LogBlock: 1, Sequence: 4294967295, ReleaseSequence: 0, AfterOffset: 48}},
			},
			Entries: []c.DirectoryEntry{{Page: 2, Offset: 36, Object: "4", Kind: "directory", Evidence: "journal", Target: "deleted", NameHex: "6162", Display: "ab", Release: &c.DirectoryRelease{RootPage: 1, BeforeRecord: 64, AfterRecord: 80}}},
		}
	}
	if !validDirectoryReport(good(), view, opts, true) || validDirectoryReport(good(), view, opts, false) {
		t.Fatal("history must be granted")
	}
	for i, change := range []func(*c.DirectoryReport){
		func(d *c.DirectoryReport) { d.Pages[2].Journal.HomePage = -1 },
		func(d *c.DirectoryReport) { d.Pages[2].Journal.HomePage = 1 },
		func(d *c.DirectoryReport) { d.Pages[2].Journal.HomePage = 2 },
		func(d *c.DirectoryReport) { d.Pages[2].Journal.AfterOffset = 16 },
		func(d *c.DirectoryReport) { d.Pages[2].Journal.AfterOffset = 64 + 1 },
		func(d *c.DirectoryReport) { d.Pages[2].Journal.AfterOffset = 256 },
		func(d *c.DirectoryReport) { d.Pages[2].Journal.Sequence = 0 },
		func(d *c.DirectoryReport) { d.Pages[2].Journal.Sequence = 5 },
		func(d *c.DirectoryReport) { d.Pages[2].Journal.VerifiedBetween = 1 },
		func(d *c.DirectoryReport) { d.Pages[2].Generation = "4" },
		func(d *c.DirectoryReport) { d.Pages[1].Parent = "3" },
		func(d *c.DirectoryReport) { d.Pages[2].Journal = nil },
		func(d *c.DirectoryReport) { d.Pages[2].Parent = "2" },
		func(d *c.DirectoryReport) { d.Pages[0].Checksum = "unavailable" },
		func(d *c.DirectoryReport) { d.Entries = nil },
		func(d *c.DirectoryReport) { d.Entries[0].Release = nil },
		func(d *c.DirectoryReport) { d.Entries[0].Release.RootPage = 0 },
		func(d *c.DirectoryReport) { d.Entries[0].Release.BeforeRecord = 80 },
		func(d *c.DirectoryReport) { d.Entries[0].Release.AfterRecord = 256 },
		func(d *c.DirectoryReport) { d.Entries[0].Release.BeforeRecord = 54 },
		func(d *c.DirectoryReport) { d.Entries[0].Release.BeforeRecord = 81 },
		func(d *c.DirectoryReport) { d.Entries[0].Release.AfterRecord = 34 },
		func(d *c.DirectoryReport) { d.Entries[0].Kind = "file" },
		func(d *c.DirectoryReport) { d.Entries[0].Evidence = "slack" },
	} {
		d := good()
		change(d)
		if validDirectoryReport(d, view, opts, true) {
			t.Fatalf("invalid witness %d accepted", i)
		}
	}
}

func TestDirectoryAdjacentReleases(t *testing.T) {
	view := c.Span{Length: 512}
	opts := f.DirectoryOptions{Limit: 8}
	makeReport := func() *c.DirectoryReport {
		root := func(at int64, id, parent, state string) c.DirectoryPage {
			return c.DirectoryPage{Span: c.Span{Offset: at, Length: 16}, Owner: id, Generation: "5", Parent: parent, Kind: "root", State: state, Checksum: "passed"}
		}
		page := func(at int64, seq, log uint32) c.DirectoryPage {
			p := root(at, "2", "", "active")
			p.Kind = "journal"
			p.Journal = &c.DirectoryJournal{HomePage: 0, Sequence: seq, ReleaseSequence: seq + 1, LogBlock: log, AfterOffset: at + 16}
			return p
		}
		entry := func(page, root int, at, record int64, id, raw, display string) c.DirectoryEntry {
			return c.DirectoryEntry{Page: page, Offset: at, Object: id, Kind: "directory", Evidence: "journal", Target: "deleted", NameHex: raw, Display: display, Release: &c.DirectoryRelease{RootPage: root, BeforeRecord: record, AfterRecord: record + 16}}
		}
		return &c.DirectoryReport{Status: "completed", Volume: "disk", BlockSize: 16, Probe: c.Probe{Matched: true, VolumeID: "disk", BlockSize: 16},
			Pages:   []c.DirectoryPage{root(0, "2", "2", "active"), root(16, "4", "2", "released"), root(32, "5", "2", "released"), page(64, 0, 2), page(48, ^uint32(0), 1)},
			Entries: []c.DirectoryEntry{entry(3, 1, 68, 96, "4", "61", "a"), entry(4, 2, 52, 128, "5", "62", "b")}}
	}
	if !validDirectoryReport(makeReport(), view, opts, true) {
		t.Fatal("adjacent release at sequence wrap")
	}
	for _, n := range []uint32{1, 16, 17, 0xffffffff} {
		sample := makeReport()
		claim := sample.Pages[4].Journal
		claim.Sequence -= n
		claim.VerifiedBetween = n
		if validDirectoryReport(sample, view, opts, true) != (n <= 16) {
			t.Fatalf("interval count %d", n)
		}
		claim.VerifiedBetween = 2
		if validDirectoryReport(sample, view, opts, true) {
			t.Fatalf("wrong count for %d", n)
		}
	}
	for i, change := range []func(*c.DirectoryReport){
		func(d *c.DirectoryReport) { d.Pages[4].Journal.AfterOffset = 176 },
		func(d *c.DirectoryReport) { d.Pages[4].Journal.AfterOffset = 80 },
		func(d *c.DirectoryReport) { d.Pages[4].Journal.AfterOffset = 0 },
		func(d *c.DirectoryReport) { d.Pages[4].Journal.Sequence = 5; d.Pages[4].Journal.ReleaseSequence = 6 },
		func(d *c.DirectoryReport) { d.Pages[4].Journal.Sequence = 0; d.Pages[4].Journal.ReleaseSequence = 1 },
		func(d *c.DirectoryReport) {
			d.Pages[4].Journal.Sequence = 1
			d.Pages[4].Journal.ReleaseSequence = 2
			d.Pages[4].Journal.AfterOffset = 80
		},
		func(d *c.DirectoryReport) { d.Entries[1].Release.AfterRecord = 64 },
		func(d *c.DirectoryReport) {
			d.Pages[3].Journal.ReleaseSequence = ^uint32(0)
			d.Pages[3].Journal.AfterOffset = 48
		},
	} {
		d := makeReport()
		change(d)
		if validDirectoryReport(d, view, opts, true) {
			t.Fatalf("contradictory shared version %d", i)
		}
	}
}
