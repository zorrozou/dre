package engine

import (
	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"testing"
)

func TestDirectoryUntracked(t *testing.T) {
	w := c.Span{Length: 32768}
	opts := f.DirectoryOptions{IncludeLive: true, Limit: 8}
	sample := func() c.DirectoryReport {
		r := exampleLeafSlots()
		r.Entries[1].Target = "untracked"
		r.Entries[1].Slot.UntrackedRecord = &c.Span{Offset: 20480, Length: 256}
		return r
	}
	ok := func(r c.DirectoryReport) bool { return validSlottedEvidence(&r, w, opts, true) }
	r := sample()
	if validSlottedReport(&r, w, opts) || !ok(r) {
		t.Fatal("requires explicit method")
	}
	r.Entries[2].Target = "untracked"
	r.Entries[2].Slot.UntrackedRecord = &c.Span{Offset: 20736, Length: 256}
	if !ok(r) {
		t.Fatal("two addresses")
	}
	r.Entries[2].Slot.UntrackedRecord.Offset = 20480
	if ok(r) {
		t.Fatal("different numbers for same address")
	}
	r.Entries[2].Object = r.Entries[1].Object
	if !ok(r) {
		t.Fatal("two names for one absent slot")
	}
	r.Entries[2].Slot.UntrackedRecord.Offset = 20736
	if ok(r) {
		t.Fatal("same number for different addresses")
	}
	for i, edit := range []func(*c.DirectoryReport){
		func(r *c.DirectoryReport) { r.Entries[1].Slot.UntrackedRecord = nil },
		func(r *c.DirectoryReport) { r.Entries[1].Slot.UntrackedRecord.Length = 512 },
		func(r *c.DirectoryReport) { r.Entries[1].Slot.UntrackedRecord.Offset++ },
		func(r *c.DirectoryReport) { r.Entries[1].Slot.UntrackedRecord.Offset = 0 },
		func(r *c.DirectoryReport) { r.Entries[1].Slot.UntrackedRecord.Offset = w.Length },
		func(r *c.DirectoryReport) { r.Entries[1].Slot.UntrackedRecord.Offset = 1536 },
		func(r *c.DirectoryReport) { r.Entries[1].Slot.UntrackedRecord.Offset = 4096 },
		func(r *c.DirectoryReport) { r.Entries[1].Slot.UntrackedRecord.Offset = 16384 },
		func(r *c.DirectoryReport) { r.Entries[1].Object = r.Pages[0].Owner },
		func(r *c.DirectoryReport) { r.Entries[1].Object = r.Entries[2].Object },
		func(r *c.DirectoryReport) { r.Entries[1].Object = r.Entries[4].Object },
		func(r *c.DirectoryReport) { r.Entries[1].Target = "deleted" },
		func(r *c.DirectoryReport) { r.Entries[1].Slot.Unused = nil },
		func(r *c.DirectoryReport) { r.Entries[1].Evidence = "row" },
		func(r *c.DirectoryReport) { r.Entries[0].Slot.UntrackedRecord = r.Entries[1].Slot.UntrackedRecord },
	} {
		r := sample()
		edit(&r)
		if ok(r) {
			t.Fatal(i)
		}
	}
}
