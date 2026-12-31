package xlsx

import (
	"bytes"
	"context"
	"encoding/xml"
	"strings"
	"unicode/utf16"
)

func (p *Probe) workbook(ctx context.Context, b []byte) bool {
	sheets, visible := false, false
	names, numbers := map[string]bool{}, map[int]bool{}
	ok := walk(ctx, b, sheetNS, "workbook", func(path []string, token xml.Token) bool {
		t, start := token.(xml.StartElement)
		if !start || len(path) < 2 {
			return true
		}
		if path[len(path)-1] == "sheets" {
			if sheets || len(path) != 2 {
				return false
			}
			sheets = true
			return true
		}
		if path[1] != "sheets" {
			return t.Name.Local != "sheet"
		}
		if len(path) != 3 || path[2] != "sheet" || len(p.ids) >= maxSheets {
			return false
		}
		name := plain(t, "name")
		if len(name) < 1 || len(name) > 124 || strings.ContainsAny(name, ":\\/?*[]") ||
			strings.HasSuffix(name, "'") || strings.HasPrefix(name, "'") || len(utf16.Encode([]rune(name))) > 31 {
			return false
		}
		key := strings.ToUpper(name)
		num, ok := natural(plain(t, "sheetId"), 1<<31-1)
		ref := attr(t, office, "id")
		if !ok || num == 0 || names[key] || numbers[num] || !id(ref) || p.ids[ref] {
			return false
		}
		switch plain(t, "state") {
		case "", "visible":
			visible = true
		case "hidden", "veryHidden":
		default:
			return false
		}
		if s := p.find; s != nil {
			state := plain(t, "state")
			s.tabs[ref] = s.query.Tab(state == "hidden" || state == "veryHidden")
		}
		names[key], numbers[num], p.ids[ref] = true, true, true
		return true
	})
	return ok && sheets && visible
}

func (p *Probe) texts(ctx context.Context, b []byte) bool {
	unique := -1
	hasText := false
	ok := walk(ctx, b, sheetNS, "sst", func(path []string, token xml.Token) bool {
		switch t := token.(type) {
		case xml.StartElement:
			switch len(path) {
			case 1:
				for _, a := range t.Attr {
					if a.Name.Space != "" {
						continue
					}
					switch a.Name.Local {
					case "count", "uniqueCount":
						v, ok := natural(a.Value, 1<<31-1)
						if !ok {
							return false
						}
						if a.Name.Local == "count" {
							p.count = v
						} else {
							unique = v
						}
					}
				}
			case 2:
				if path[1] != "si" {
					return false
				}
				hasText = false
				if s := p.find; s != nil {
					s.text = s.text[:0]
				}
			case 3:
				if path[2] != "t" || hasText {
					return false
				}
				hasText = true
			default:
				return false
			}
		case xml.EndElement:
			if len(path) == 2 {
				if !hasText {
					return false
				}
				if s := p.find; s != nil {
					s.query.Shared(s.text)
				}
				p.stats.Strings++
			}
		case xml.CharData:
			if s := p.find; s != nil && len(path) == 3 {
				s.text = append(s.text, t...)
			}
			if len(path) != 3 && len(bytes.TrimSpace(t)) != 0 {
				return false
			}
		}
		return true
	})
	return ok && (unique < 0 || unique == p.stats.Strings)
}
