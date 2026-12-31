package engine

import (
	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"testing"
)

func TestDirectoryFileHistoryProof(t *testing.T) {
	const b = 1024
	w := c.Span{Length: 10 * b}
	opt := f.DirectoryOptions{Limit: 8}
	valid := func() *c.DirectoryReport {
		return &c.DirectoryReport{Status: "completed", BlockSize: b, Volume: "sample", Probe: c.Probe{Matched: true, VolumeID: "sample", BlockSize: b},
			Pages: []c.DirectoryPage{
				{Span: c.Span{Offset: b, Length: b}, Owner: "2", Generation: "7", Parent: "2", Kind: "root", State: "active", Checksum: "passed"},
				{Span: c.Span{Offset: 2 * b, Length: b}, Owner: "2", Generation: "7", Kind: "journal", State: "active", Checksum: "passed",
					Journal: &c.DirectoryJournal{HomePage: 0, LogBlock: 3, Sequence: 4294967295, ReleaseSequence: 0, AfterOffset: 3 * b}}},
			Entries: []c.DirectoryEntry{
				{Page: 1, Offset: 2*b + 24, Object: "31", Kind: "file", Evidence: "journal", Target: "deleted", Display: "a", NameHex: "61", FileRelease: &c.DirectoryFileRelease{BeforeRecord: 4*b + 256, AfterRecord: 5*b + 256, CurrentRecord: 6*b + 256, RecordSize: 256, Generation: "42"}},
				{Page: 1, Offset: 2*b + 36, Object: "32", Kind: "file", Evidence: "journal", Target: "deleted", Display: "b", NameHex: "62", FileRelease: &c.DirectoryFileRelease{BeforeRecord: 4*b + 512, AfterRecord: 5*b + 512, CurrentRecord: 6*b + 512, RecordSize: 256, Generation: "44"}}}}
	}
	check := func(d *c.DirectoryReport) bool { return validDirectoryReportScope(d, w, opt, true, true) }
	if !check(valid()) || validDirectoryReport(valid(), w, opt, true) || validDirectoryReportScope(valid(), w, opt, false, true) {
		t.Fatal("wrong grant")
	}
	type change func(*c.DirectoryEntry, *c.DirectoryFileRelease, *c.DirectoryJournal)
	for i, mutate := range []change{
		func(e *c.DirectoryEntry, _ *c.DirectoryFileRelease, _ *c.DirectoryJournal) {
			e.Release = &c.DirectoryRelease{}
		},
		func(e *c.DirectoryEntry, _ *c.DirectoryFileRelease, _ *c.DirectoryJournal) { e.FileRelease = nil },
		func(e *c.DirectoryEntry, _ *c.DirectoryFileRelease, _ *c.DirectoryJournal) {
			e.Page = 0
			e.Offset = b + 24
		},
		func(e *c.DirectoryEntry, _ *c.DirectoryFileRelease, _ *c.DirectoryJournal) { e.Object = "32" },
		func(e *c.DirectoryEntry, _ *c.DirectoryFileRelease, _ *c.DirectoryJournal) { e.Object = "2" },
		func(e *c.DirectoryEntry, _ *c.DirectoryFileRelease, _ *c.DirectoryJournal) { e.Kind = "directory" },
		func(e *c.DirectoryEntry, _ *c.DirectoryFileRelease, _ *c.DirectoryJournal) { e.Evidence = "row" },
		func(e *c.DirectoryEntry, _ *c.DirectoryFileRelease, _ *c.DirectoryJournal) { e.Target = "allocated" },
		func(e *c.DirectoryEntry, _ *c.DirectoryFileRelease, _ *c.DirectoryJournal) { e.Offset = 2*b + 4 },
		func(e *c.DirectoryEntry, _ *c.DirectoryFileRelease, _ *c.DirectoryJournal) { e.Offset = 3*b - 20 },
		func(e *c.DirectoryEntry, _ *c.DirectoryFileRelease, _ *c.DirectoryJournal) { e.Offset++ },
		func(_ *c.DirectoryEntry, p *c.DirectoryFileRelease, _ *c.DirectoryJournal) { p.BeforeRecord++ },
		func(_ *c.DirectoryEntry, p *c.DirectoryFileRelease, _ *c.DirectoryJournal) { p.CurrentRecord -= 256 },
		func(_ *c.DirectoryEntry, p *c.DirectoryFileRelease, _ *c.DirectoryJournal) {
			p.AfterRecord = p.BeforeRecord
		},
		func(_ *c.DirectoryEntry, p *c.DirectoryFileRelease, _ *c.DirectoryJournal) { p.BeforeRecord = b + 256 },
		func(_ *c.DirectoryEntry, p *c.DirectoryFileRelease, _ *c.DirectoryJournal) {
			p.CurrentRecord = 2*b + 256
		},
		func(_ *c.DirectoryEntry, p *c.DirectoryFileRelease, _ *c.DirectoryJournal) { p.AfterRecord = 3*b + 256 },
		func(_ *c.DirectoryEntry, p *c.DirectoryFileRelease, _ *c.DirectoryJournal) {
			p.BeforeRecord = 10*b + 256
		},
		func(_ *c.DirectoryEntry, p *c.DirectoryFileRelease, _ *c.DirectoryJournal) { p.RecordSize = 0 },
		func(_ *c.DirectoryEntry, p *c.DirectoryFileRelease, _ *c.DirectoryJournal) { p.RecordSize = 192 },
		func(_ *c.DirectoryEntry, p *c.DirectoryFileRelease, _ *c.DirectoryJournal) { p.RecordSize = 128 },
		func(_ *c.DirectoryEntry, p *c.DirectoryFileRelease, _ *c.DirectoryJournal) { p.Generation = "0" },
		func(_ *c.DirectoryEntry, p *c.DirectoryFileRelease, _ *c.DirectoryJournal) { p.Generation = "004" },
		func(_ *c.DirectoryEntry, p *c.DirectoryFileRelease, _ *c.DirectoryJournal) {
			p.Generation = "4294967296"
		},
		func(_ *c.DirectoryEntry, _ *c.DirectoryFileRelease, j *c.DirectoryJournal) {
			j.VerifiedBetween = 1
			j.ReleaseSequence = 1
		},
		func(_ *c.DirectoryEntry, _ *c.DirectoryFileRelease, j *c.DirectoryJournal) { j.LogBlock = 0 },
	} {
		d := valid()
		e := &d.Entries[0]
		mutate(e, e.FileRelease, d.Pages[1].Journal)
		if check(d) {
			t.Fatal("accepted invalid file proof", i)
		}
	}
}
