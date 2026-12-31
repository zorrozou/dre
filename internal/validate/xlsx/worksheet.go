package xlsx

import (
	"bytes"
	"context"
	"encoding/xml"
	"math"
	"strconv"
	"strings"
)

const (
	maxRow = 1048576
	maxCol = 16384
)

type cell struct{ row, col int }

func address(s string) (cell, bool) {
	col, i := 0, 0
	for i < len(s) && s[i] >= 'A' && s[i] <= 'Z' {
		if i == 3 {
			return cell{}, false
		}
		col = col*26 + int(s[i]-'A') + 1
		i++
	}
	row, ok := natural(s[i:], maxRow)
	return cell{row, col}, ok && row > 0 && col > 0 && col <= maxCol
}

type sheet struct {
	p                               *Probe
	first, last                     cell
	bounded, data                   bool
	row, col                        int
	kind                            string
	text                            [128]byte
	length                          int
	value, inline, literal, formula bool
}

func (s *sheet) bounds(ref string) bool {
	if s.bounded || s.data {
		return false
	}
	lo, hi, pair := strings.Cut(ref, ":")
	if !pair {
		hi = lo
	}
	a, ok := address(lo)
	b, g := address(hi)
	if !ok || !g || a.row > b.row || a.col > b.col {
		return false
	}
	s.first, s.last, s.bounded = a, b, true
	return true
}

func (s *sheet) enter(path []string, t xml.StartElement) bool {
	if len(path) < 2 {
		return true
	}
	if t.Name.Local == "dimension" {
		return len(path) == 2 && s.bounds(plain(t, "ref"))
	}
	if path[1] != "sheetData" {
		switch t.Name.Local {
		case "c", "row", "sheetData":
			return false
		}
		return true
	}
	switch len(path) {
	case 2:
		if s.data {
			return false
		}
		s.data = true
	case 3:
		row, ok := natural(plain(t, "r"), maxRow)
		if !ok || path[2] != "row" || row <= s.row {
			return false
		}
		s.row, s.col = row, 0
	case 4:
		a, ok := address(plain(t, "r"))
		if !ok || path[3] != "c" || a.row != s.row || a.col <= s.col {
			return false
		}
		if s.bounded && (a.row < s.first.row || a.row > s.last.row || a.col < s.first.col || a.col > s.last.col) {
			return false
		}
		s.col = a.col
		s.kind = plain(t, "t")
		switch s.kind {
		case "", "s", "b", "n", "str", "e", "inlineStr":
		default:
			return false
		}
		s.value, s.inline, s.literal, s.formula = false, false, false, false
		s.length = 0
		if q := s.p.find; q != nil && s.kind == "inlineStr" {
			q.text = q.text[:0]
		}
	case 5:
		switch path[4] {
		case "v":
			if s.value || s.kind == "inlineStr" {
				return false
			}
			s.value = true
		case "is":
			if s.inline || s.kind != "inlineStr" {
				return false
			}
			s.inline = true
		case "f":
			if s.formula || s.value || s.kind == "inlineStr" || s.kind == "s" {
				return false
			}
			s.formula = true
		default:
			return false
		}
	case 6:
		if path[4] != "is" || path[5] != "t" || s.literal {
			return false
		}
		s.literal = true
	default:
		return false
	}
	return true
}

func (s *sheet) finish() bool {
	if !s.value && !s.inline && !s.formula {
		return s.kind == "" || s.kind == "n"
	}
	raw := string(s.text[:s.length])
	switch s.kind {
	case "s":
		n, ok := natural(raw, 1<<31-1)
		if !ok {
			return false
		}
		s.p.highest = max(s.p.highest, n)
		s.p.stats.References++
		if q := s.p.find; q != nil && !q.query.Reference(q.tab, s.row, s.col, n) {
			return false
		}
	case "inlineStr":
		if !s.inline || !s.literal {
			return false
		}
		if q := s.p.find; q != nil {
			q.query.Inline(q.tab, s.row, s.col, q.text)
		}
	case "b":
		if raw != "0" && raw != "1" {
			return false
		}
	case "", "n":
		if !s.formula || raw != "" {
			if strings.ContainsAny(raw, "xX_") {
				return false
			}
			x, e := strconv.ParseFloat(raw, 64)
			if e != nil || math.IsInf(x, 0) || math.IsNaN(x) {
				return false
			}
		}
	case "e":
		if raw == "" {
			return false
		}
	case "str":
		if !s.value {
			return false
		}
	}
	s.p.stats.Cells++
	return true
}

func (s *sheet) visit(path []string, token xml.Token) bool {
	switch t := token.(type) {
	case xml.StartElement:
		return s.enter(path, t)
	case xml.EndElement:
		if len(path) == 4 && path[1] == "sheetData" {
			return s.finish()
		}
	case xml.CharData:
		if len(path) < 2 || path[1] != "sheetData" {
			return true
		}
		if len(path) == 5 && path[4] == "v" {
			if s.kind == "str" {
				return true
			}
			if len(t) > len(s.text)-s.length {
				return false
			}
			s.length += copy(s.text[s.length:], t)
		} else if len(path) == 5 && path[4] == "f" || len(path) == 6 && path[5] == "t" {
			// Only an explicit text query inspects inline text.
			if q := s.p.find; q != nil && len(path) == 6 {
				q.text = append(q.text, t...)
			}
			return true
		} else if len(bytes.TrimSpace(t)) != 0 {
			return false
		}
	}
	return true
}

func (p *Probe) worksheet(ctx context.Context, b []byte) bool {
	s := sheet{p: p}
	return walk(ctx, b, sheetNS, "worksheet", s.visit) && s.data
}
