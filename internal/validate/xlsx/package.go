// Package xlsx checks a limited set of SpreadsheetML parts. It accepts
// bytes only from a ZIP checker that independently verifies the member.
package xlsx

import (
	"context"
	"strings"
)

const (
	maxNames   = 4096
	maxPart    = 8 << 20
	maxBytes   = 32 << 20
	maxSheets  = 1024
	types      = "[Content_Types].xml"
	root       = "_rels/.rels"
	book       = "xl/workbook.xml"
	links      = "xl/_rels/workbook.xml.rels"
	shared     = "xl/sharedStrings.xml"
	worksheets = "xl/worksheets/"
	formats    = "http://schemas.openxmlformats.org/"
	sheetNS    = formats + "spreadsheetml/2006/main"
	relNS      = formats + "package/2006/relationships"
	office     = formats + "officeDocument/2006/relationships"
	typeNS     = formats + "package/2006/content-types"
	docType    = "application/vnd.openxmlformats-officedocument.spreadsheetml."
)

type Stats struct {
	Sheets, Cells, References, Strings int
}

type part struct {
	name string
	size int
}

type Probe struct {
	find                 *lookup
	bad, ready           bool
	names                map[string]string
	namesLeft, bytesLeft int
	needed               map[int64]part
	seen                 map[string]bool
	media                map[string]string
	fromBook             map[string]string
	ids                  map[string]bool
	hasRoot, hasShared   bool
	sheets               map[string]bool
	highest, count       int
	stats                Stats
}

func New(count uint64) *Probe {
	if count < 5 || count > maxNames {
		return nil
	}
	return &Probe{names: make(map[string]string), namesLeft: int(count), bytesLeft: maxBytes,
		needed: make(map[int64]part), seen: make(map[string]bool), media: make(map[string]string),
		ids: make(map[string]bool), fromBook: make(map[string]string), sheets: make(map[string]bool),
		highest: -1, count: -1}
}

// Accept only unambiguous conventional ASCII package paths. Do not
// normalize path traversal, encoded characters or a second URI scheme.
func canonical(name string) bool {
	if len(name) < 1 || len(name) > 255 || strings.HasPrefix(name, "/") || strings.Contains(name, "//") {
		return false
	}
	for _, b := range []byte(name) {
		if b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' {
			continue
		}
		switch b {
		case '/', '[', ']', '.', '_', '-':
		default:
			return false
		}
	}
	for part := range strings.SplitSeq(name, "/") {
		if part == "" || strings.HasSuffix(part, ".") {
			return false
		}
	}
	return true
}

func sheetPath(name string) bool {
	part, ok := strings.CutPrefix(name, worksheets)
	return ok && strings.HasSuffix(part, ".xml") && len(part) > 4 && !strings.Contains(part, "/")
}

func (p *Probe) Register(offset int64, name []byte, size uint64) {
	if p == nil || p.bad {
		return
	}
	if p.ready || p.namesLeft <= 0 || len(name) > 255 || offset < 0 {
		p.bad = true
		return
	}
	p.namesLeft--
	s := string(name)
	if !canonical(s) {
		p.bad = true
		return
	}
	key := strings.ToLower(s)
	if p.names[key] != "" || key == "xl/vbaproject.bin" {
		p.bad = true
		return
	}
	p.names[key] = s
	switch s {
	case types, root, book, links, shared:
	default:
		if !sheetPath(s) {
			return
		}
	}
	if size == 0 || size > maxPart || size > uint64(p.bytesLeft) || p.needed[offset].name != "" {
		p.bad = true
		return
	}
	p.bytesLeft -= int(size)
	p.needed[offset] = part{s, int(size)}
}
func (p *Probe) has(s string) bool { return s != "" && p.names[strings.ToLower(s)] == s }

func (p *Probe) Ready() bool {
	if p == nil || p.bad {
		return false
	}
	if !p.ready {
		p.ready = p.namesLeft == 0 && p.has(types) && p.has(root) && p.has(book) && p.has(links)
		p.bad = !p.ready
	}
	return p.ready
}

func (p *Probe) Want(offset int64) bool { return p.Ready() && p.needed[offset].name != "" }

func (p *Probe) Observe(ctx context.Context, offset int64, body []byte) error {
	if !p.Want(offset) {
		return nil
	}
	part := p.needed[offset]
	delete(p.needed, offset)
	if len(body) != part.size || p.seen[part.name] {
		p.bad = true
		return nil
	}
	p.seen[part.name] = true
	var ok bool
	switch part.name {
	case types:
		ok = p.contentTypes(ctx, body)
	case root, links:
		ok = p.relationships(ctx, body, part.name == links)
	case book:
		ok = p.workbook(ctx, body)
	case shared:
		ok = p.texts(ctx, body)
	default:
		ok = (p.find == nil || p.selectTab(part.name)) && p.worksheet(ctx, body)
		if ok {
			p.sheets[part.name] = true
		}
	}
	if !ok {
		p.bad = true
	}
	return ctx.Err()
}

// Final is meaningful only after all member CRCs, sizes and boundaries
// have passed. Other spreadsheet features are outside this profile.
func (p *Probe) Final() (Stats, bool) {
	if !p.Ready() || len(p.needed) != 0 || !p.hasRoot || p.media[book] != docType+"sheet.main+xml" ||
		len(p.ids) == 0 || len(p.ids) != len(p.fromBook) || len(p.ids) != len(p.sheets) || p.stats.Cells == 0 {
		return Stats{}, false
	}
	assigned := make(map[string]bool)
	for id := range p.ids {
		target := p.fromBook[id]
		if assigned[target] || !p.sheets[target] || p.media[target] != docType+"worksheet+xml" {
			return Stats{}, false
		}
		assigned[target] = true
	}
	if p.hasShared != p.has(shared) || p.hasShared && p.media[shared] != docType+"sharedStrings+xml" ||
		p.highest >= p.stats.Strings || p.count >= 0 && p.count != p.stats.References {
		return Stats{}, false
	}
	p.stats.Sheets = len(p.ids)
	return p.stats, true
}
