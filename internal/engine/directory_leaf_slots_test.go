package engine

import (
	"fmt"
	"strings"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func exampleLeafSlots() c.DirectoryReport {
	r := exampleSlottedReport()
	ref := c.DirectoryLeaf{Index: c.Span{Offset: 16384, Length: 4096}, IndexSHA256: strings.Repeat("a", 64), Pages: 2, Entries: 6, Stale: 2}
	p := &r.Pages[1]
	p.Kind = "leaf-data"
	p.Leaf = &ref
	q := *p
	clone := ref
	clone.Ordinal = 1
	q.Leaf = &clone
	rec := *p.InodeRecord
	q.InodeRecord = &rec
	q.Offset = 4096
	r.Pages = append(r.Pages, q)
	pos := int64(4112)
	r.Entries = append(r.Entries, c.DirectoryEntry{Page: 2, Offset: pos, Object: "6", Kind: "file", Evidence: "row", NameHex: "6678", Display: "fx", Target: "allocated",
		Slot: &c.DirectorySlot{Length: 16, ObjectBytes: 8, TagOffset: &pos, NameHash: "00000e03"}})
	return r
}

func TestLeafSlotEvidence(t *testing.T) {
	w := c.Span{Length: 20480}
	opt := f.DirectoryOptions{IncludeLive: true, Limit: 8}
	ok := func(r c.DirectoryReport) bool { return validSlottedReport(&r, w, opt) }
	r := exampleLeafSlots()
	if !ok(r) {
		t.Fatal("out-of-order physical pages")
	}
	opt.IncludeLive = false
	if ok(r) {
		t.Fatal("grant")
	}
	r.Entries = r.Entries[1:3]
	if !ok(r) {
		t.Fatal("slack")
	}
	opt.IncludeLive = true
	changes := []func(*c.DirectoryReport){
		func(r *c.DirectoryReport) { r.Pages[1].Leaf = nil },
		func(r *c.DirectoryReport) { r.Pages[1].Kind = "block" },
		func(r *c.DirectoryReport) { r.Pages[2].Kind = "short" },
		func(r *c.DirectoryReport) { r.Pages[0].Leaf = r.Pages[1].Leaf },
		func(r *c.DirectoryReport) { r.Pages[1].Leaf.Ordinal = 1 },
		func(r *c.DirectoryReport) { r.Pages[2].Leaf.Ordinal = 0 },
		func(r *c.DirectoryReport) { r.Pages[2].Leaf = nil },
		func(r *c.DirectoryReport) { r.Pages[2].Leaf.IndexSHA256 = strings.Repeat("1", 64) },
		func(r *c.DirectoryReport) { r.Pages[2].Owner = "3" },
		func(r *c.DirectoryReport) { r.Pages[2].Generation = "9" },
		func(r *c.DirectoryReport) { r.Pages[2].Parent = "5" },
		func(r *c.DirectoryReport) { r.Pages[2].InodeRecord.Offset += 256 },
		func(r *c.DirectoryReport) { r.Pages[2].InodeRecord = nil },
		func(r *c.DirectoryReport) { r.Pages[2].Length = 1024 },
		func(r *c.DirectoryReport) { r.Pages[2].Offset = 8192 },
		func(r *c.DirectoryReport) { r.Pages[2].Offset = 16384 },
		func(r *c.DirectoryReport) { r.Entries[1].Slot.Unused.Offset -= 8 },
		func(r *c.DirectoryReport) { r.Entries[1].Slot.NameHash = r.Entries[2].Slot.NameHash },
		func(r *c.DirectoryReport) { r.Entries[4].Slot.NameHash = r.Entries[1].Slot.NameHash },
		func(r *c.DirectoryReport) {
			r.Entries[4].Offset -= 8
			*r.Entries[4].Slot.TagOffset = r.Entries[4].Offset
		},
	}
	for i, edit := range changes {
		r := exampleLeafSlots()
		edit(&r)
		if ok(r) {
			t.Fatal(i)
		}
	}
	cases := []func(*c.DirectoryLeaf){
		func(v *c.DirectoryLeaf) { v.Pages = 1 },
		func(v *c.DirectoryLeaf) { v.Pages = 3 },
		func(v *c.DirectoryLeaf) { v.Pages = -1 },
		func(v *c.DirectoryLeaf) { v.Index.Offset = 4096 },
		func(v *c.DirectoryLeaf) { v.Index.Offset = 1024 },
		func(v *c.DirectoryLeaf) { v.Index.Offset += 1024 },
		func(v *c.DirectoryLeaf) { v.Index.Offset = 12289 },
		func(v *c.DirectoryLeaf) { v.Index.Length = 1024 },
		func(v *c.DirectoryLeaf) { v.Stale = 1 },
		func(v *c.DirectoryLeaf) { v.Entries = 5 },
		func(v *c.DirectoryLeaf) { v.Entries = 510 },
		func(v *c.DirectoryLeaf) { v.Entries = 1 << 30 },
		func(v *c.DirectoryLeaf) { v.IndexSHA256 = strings.Repeat("0", 63) },
		func(v *c.DirectoryLeaf) { v.IndexSHA256 = strings.Repeat("F", 64) },
		func(v *c.DirectoryLeaf) { v.IndexSHA256 = strings.Repeat("?", 64) },
	}
	for i, edit := range cases {
		r := exampleLeafSlots()
		edit(r.Pages[1].Leaf)
		edit(r.Pages[2].Leaf)
		if ok(r) {
			t.Fatal(i)
		}
	}
	fmt.Println("V4 leaf report changes", len(changes), len(cases))
}
