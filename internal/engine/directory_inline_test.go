package engine

import (
	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"testing"
)

func TestInlineDirectoryEvidence(t *testing.T) {
	opts := f.DirectoryOptions{Limit: 100}
	record := c.Span{Offset: 4096 + 256, Length: 256}
	w := c.Span{Length: 16384}
	makeReport := func() c.DirectoryReport {
		v := record
		first := c.DirectoryPage{Span: c.Span{Offset: v.Offset + 44, Length: 56}, InodeRecord: &v, Owner: "13", Parent: "2", Generation: "39", State: "active", Checksum: "passed", Kind: "inline"}
		extra := first
		extra.Span = c.Span{Offset: v.Offset + 188, Length: 68}
		extra.Kind = "inline-extra"
		root := c.DirectoryPage{Span: c.Span{Offset: 8192, Length: 4096}, Owner: "2", Parent: "2", Generation: "0", State: "active", Kind: "root", Checksum: "passed"}
		row := c.DirectoryEntry{Page: 1, Offset: extra.Offset, Object: "20", Kind: "file", Evidence: "slack", Target: "deleted", NameHex: "616263", Display: "abc"}
		return c.DirectoryReport{Driver: c.DriverSpec{Name: "ext4"}, Probe: c.Probe{Matched: true, VolumeID: "dev", BlockSize: 4096}, BlockSize: 4096, Volume: "dev", Status: "completed", Pages: []c.DirectoryPage{first, extra, root}, Entries: []c.DirectoryEntry{row}}
	}
	r := makeReport()
	if !validDirectoryReport(&r, w, opts, false) {
		t.Fatal("valid inline evidence")
	}
	for i, change := range []func(*c.DirectoryReport){
		func(r *c.DirectoryReport) { r.Pages[0].InodeRecord = nil },
		func(r *c.DirectoryReport) { r.Pages[0].InodeRecord.Length = 192 },
		func(r *c.DirectoryReport) { r.Pages[0].Offset += 4 },
		func(r *c.DirectoryReport) { r.Pages[1].Length += 4 },
		func(r *c.DirectoryReport) { r.Pages[1].Parent = "3" },
		func(r *c.DirectoryReport) { r.Pages[1].Generation = "41" },
		func(r *c.DirectoryReport) { r.Pages[1].Checksum = "unavailable" },
		func(r *c.DirectoryReport) { r.Pages[1].InodeRecord = &c.Span{Offset: 4096, Length: 256} },
		func(r *c.DirectoryReport) { r.Pages[1].State = "released" },
		func(r *c.DirectoryReport) { r.Pages[1].Journal = &c.DirectoryJournal{} },
		func(r *c.DirectoryReport) { r.Pages[0], r.Pages[1] = r.Pages[1], r.Pages[0] },
		func(r *c.DirectoryReport) { r.Pages[2].Offset = 4096 },
		func(r *c.DirectoryReport) { r.Pages[2].Owner = "13" },
		func(r *c.DirectoryReport) { r.Entries[0].Offset++ },
		func(r *c.DirectoryReport) { r.Entries[0].Offset += 60 },
		func(r *c.DirectoryReport) { r.Entries[0].Target = "allocated" },
		func(r *c.DirectoryReport) { r.Entries[0].Evidence = "journal" },
	} {
		r := makeReport()
		change(&r)
		if validDirectoryReport(&r, w, opts, true) {
			t.Fatalf("accepted inconsistent directory evidence %d", i)
		}
	}
}
