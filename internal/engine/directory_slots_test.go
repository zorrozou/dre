package engine

import (
	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"testing"
)

func exampleSlottedReport() c.DirectoryReport {
	gap := c.Span{Offset: 8240, Length: 48}
	end := int64(8288)
	return c.DirectoryReport{
		Probe:  c.Probe{Matched: true, VolumeID: "fixture", BlockSize: 1024},
		Volume: "fixture", BlockSize: 1024, Status: "partial",
		Pages: []c.DirectoryPage{
			{InodeRecord: &c.Span{Offset: 1024, Length: 256}, Span: c.Span{Offset: 1124, Length: 26}, Owner: "1", Parent: "1", Generation: "1", Kind: "short", State: "active", Checksum: "unavailable"},
			{InodeRecord: &c.Span{Offset: 1280, Length: 256}, Span: c.Span{Offset: 8192, Length: 4096}, Owner: "2", Parent: "1", Generation: "2", Kind: "block", State: "active", Checksum: "unavailable"},
		},
		Entries: []c.DirectoryEntry{
			{Offset: 1130, Page: 0, Object: "2", Kind: "directory", Evidence: "row", NameHex: "6162", Display: "ab", Target: "allocated", Slot: &c.DirectorySlot{Length: 10, ObjectBytes: 4}},
			{Offset: 8240, Page: 1, Object: "3", Kind: "file", Evidence: "slack", NameHex: "6768", Display: "gh", Target: "deleted", Slot: &c.DirectorySlot{Length: 24, ObjectBytes: 4, TagOffset: &gap.Offset, Unused: &gap, NameHash: "00000e02"}},
			{Offset: 8264, Page: 1, Object: "4", Kind: "unknown", Evidence: "slack", NameHex: "6566", Display: "ef", Target: "deleted", Slot: &c.DirectorySlot{Length: 24, ObjectBytes: 8, TagOffset: &gap.Offset, Unused: &gap, NameHash: "00000e01"}},
			{Offset: 8288, Page: 1, Object: "5", Kind: "file", Evidence: "row", NameHex: "6364", Display: "cd", Target: "allocated", Slot: &c.DirectorySlot{Length: 16, ObjectBytes: 8, TagOffset: &end, NameHash: "00000e00"}},
		},
	}
}

func TestDirectorySlotBounds(t *testing.T) {
	span := c.Span{Length: 16384}
	opt := f.DirectoryOptions{IncludeLive: true, Limit: 6}
	ok := func(r c.DirectoryReport) bool { return validSlottedReport(&r, span, opt) }
	r := exampleSlottedReport()
	if !ok(r) {
		t.Fatal("valid")
	}
	opt.IncludeLive = false
	if ok(r) {
		t.Fatal("live grant")
	}
	r.Entries = r.Entries[1:3]
	if !ok(r) {
		t.Fatal("slack only")
	}
	opt.IncludeLive = true
	opt.Limit = 5
	if ok(exampleSlottedReport()) {
		t.Fatal("bound")
	}
	opt.Limit = 6
	cases := []func(*c.DirectoryReport){
		func(r *c.DirectoryReport) { r.Status = "completed" },
		func(r *c.DirectoryReport) { r.BlockSize = 2048 },
		func(r *c.DirectoryReport) { r.Probe.Matched = false },
		func(r *c.DirectoryReport) { r.Pages[0].Journal = &c.DirectoryJournal{} },
		func(r *c.DirectoryReport) { r.Pages[1].Owner = "1" },
		func(r *c.DirectoryReport) { r.Pages[1].Parent = "" },
		func(r *c.DirectoryReport) { r.Pages[0].InodeRecord = nil },
		func(r *c.DirectoryReport) { r.Pages[1].InodeRecord.Offset = 1024 },
		func(r *c.DirectoryReport) { r.Pages[0].InodeRecord.Length = 192 },
		func(r *c.DirectoryReport) { r.Pages[0].Offset = 1023 },
		func(r *c.DirectoryReport) { r.Pages[1].Offset = 1024 },
		func(r *c.DirectoryReport) { r.Pages[1].InodeRecord.Offset = 9216 },
		func(r *c.DirectoryReport) { r.Pages[1].Offset++ },
		func(r *c.DirectoryReport) { r.Pages[1].Length = 3072 },
		func(r *c.DirectoryReport) { r.Pages[1].Length = 16384 },
		func(r *c.DirectoryReport) { r.Pages[1].Kind = "leaf" },
		func(r *c.DirectoryReport) { r.Entries[0].Slot = nil },
		func(r *c.DirectoryReport) { r.Entries[0].Slot.Length = 21 },
		func(r *c.DirectoryReport) { r.Entries[0].Slot.ObjectBytes = 5 },
		func(r *c.DirectoryReport) { r.Entries[0].Kind = "unknown" },
		func(r *c.DirectoryReport) { r.Entries[1].Target = "allocated" },
		func(r *c.DirectoryReport) { r.Entries[2].Release = &c.DirectoryRelease{} },
		func(r *c.DirectoryReport) { r.Entries[1].NameHex = "0E" },
		func(r *c.DirectoryReport) { r.Entries[1].Display = "another" },
		func(r *c.DirectoryReport) { r.Entries[2].Slot.TagOffset = nil },
		func(r *c.DirectoryReport) { r.Entries[2].Slot.TagOffset = &r.Entries[3].Offset },
		func(r *c.DirectoryReport) { r.Entries[2].Slot.ObjectBytes = 4 },
		func(r *c.DirectoryReport) { r.Entries[2].Slot.Unused.Length = 40 },
		func(r *c.DirectoryReport) { r.Entries[1].Slot.Unused.Length = 56 },
		func(r *c.DirectoryReport) { r.Entries[2].Slot.Unused = nil },
		func(r *c.DirectoryReport) { r.Entries[2].Slot.NameHash = "1234567X" },
		func(r *c.DirectoryReport) { r.Entries[2].Offset = 8248 },
		func(r *c.DirectoryReport) { r.Entries[2].Page = 9 },
		func(r *c.DirectoryReport) { r.Entries[3].Evidence = "slack" },
		func(r *c.DirectoryReport) { r.Entries[3].Slot.ObjectBytes = 4 },
	}
	for i, edit := range cases {
		r := exampleSlottedReport()
		edit(&r)
		if ok(r) {
			t.Fatal(i)
		}
	}
}
