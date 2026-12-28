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
