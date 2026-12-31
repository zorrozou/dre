package engine

import (
	"fmt"
	"strings"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestDirectoryMapping(t *testing.T) {
	w := c.Span{Length: 24576}
	opt := f.DirectoryOptions{IncludeLive: true, Limit: 10}
	makeReport := func() c.DirectoryReport {
		r := exampleLeafSlots()
		r.Pages[1].Mapping = &c.DirectoryMapping{Blocks: []c.DirectoryMapPage{
			{Span: c.Span{Offset: 20480, Length: 1024}, SHA256: strings.Repeat("8", 64)},
			{Span: c.Span{Offset: 21504, Length: 1024}, SHA256: strings.Repeat("c", 64)},
		}}
		for _, p := range r.Pages[1:] {
			p.Leaf.MappingPages = 2
		}
		return r
	}
	ok := func(r c.DirectoryReport) bool { return validSlottedReport(&r, w, opt) }
	if !ok(makeReport()) {
		t.Fatal("valid report")
	}
	opt.Limit = 9
	if ok(makeReport()) {
		t.Fatal("unaccounted second tree page")
	}
	opt.Limit = 100
	for i, change := range []func([]c.DirectoryPage){
		func(p []c.DirectoryPage) { p[1].Mapping = nil },
		func(p []c.DirectoryPage) { p[1].Mapping.Blocks = nil },
		func(p []c.DirectoryPage) { p[1].Mapping.Blocks = p[1].Mapping.Blocks[:1] },
		func(p []c.DirectoryPage) { p[0].Mapping = p[1].Mapping },
		func(p []c.DirectoryPage) { p[2].Mapping = p[1].Mapping },
		func(p []c.DirectoryPage) { p[2].Leaf.MappingPages = 0 },
		func(p []c.DirectoryPage) { p[1].Leaf.MappingPages = -1; p[2].Leaf.MappingPages = -1 },
		func(p []c.DirectoryPage) { p[1].Leaf.MappingPages = 65; p[2].Leaf.MappingPages = 65 },
		func(p []c.DirectoryPage) { p[1].Mapping.Blocks[0].Length = 512 },
		func(p []c.DirectoryPage) { p[1].Mapping.Blocks[1].Offset++ },
		func(p []c.DirectoryPage) { p[1].Mapping.Blocks[0].Offset = 24576 },
		func(p []c.DirectoryPage) { p[1].Mapping.Blocks[0].Offset = 21504 },
		func(p []c.DirectoryPage) { p[1].Mapping.Blocks[1].Offset = 1024 },
		func(p []c.DirectoryPage) { p[1].Mapping.Blocks[1].Offset = 8192 },
		func(p []c.DirectoryPage) { p[1].Mapping.Blocks[0].Offset = 4096 },
		func(p []c.DirectoryPage) { p[1].Mapping.Blocks[0].Offset = 16384 },
		func(p []c.DirectoryPage) { p[1].Mapping.Blocks[0].SHA256 = "ab" },
		func(p []c.DirectoryPage) { p[1].Mapping.Blocks[0].SHA256 = strings.Repeat("g", 64) },
		func(p []c.DirectoryPage) { p[1].Mapping.Blocks[1].SHA256 = strings.Repeat("C", 64) },
	} {
		r := makeReport()
		change(r.Pages)
		if ok(r) {
			t.Fatal("accepted", i)
		}
	}
	fmt.Println("XF07w reports", 19, 1)
}
