// Package cells accumulates a bounded list of text locations. No
// worksheet names, cell values or formulas are included in the result.
package cells

import (
	"bytes"
	"cmp"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	c "github.com/zorrozou/dre/internal/contracts"
)

const (
	MaxBytes = 64 << 20
	MaxHits  = 256
	MaxText  = 1024
)

var ErrWorkbook = errors.New("no complete workbook in the supported profile")

// Query is a case-sensitive literal match on stored text. Contains
// selects substring matching. Limit bounds positions, not total matches.
type Query struct {
	Text     string `json:"-"`
	Contains bool   `json:"contains,omitempty"`
	Limit    int    `json:"limit"`
}

// Hit uses one-based positions in workbook order, including hidden tabs
// when numbering. No text or sheet names are returned.
type Hit struct {
	Sheet  int `json:"sheet"`
	Row    int `json:"row"`
	Column int `json:"column"`
}

// Report is published only after checking the entire file. TextCells
// counts text in visible worksheets. Hidden rows and columns within
// those worksheets are included. Cells includes other checked cell types.
type Report struct {
	Format       string `json:"format"`
	SHA256       string `json:"sha256"`
	Bytes        int64  `json:"bytes"`
	Sheets       int    `json:"sheets"`
	HiddenSheets int    `json:"hidden_sheets"`
	Cells        int    `json:"cells"`
	TextCells    int    `json:"text_cells"`
	Matches      int    `json:"matches"`
	Truncated    bool   `json:"truncated"`
	Hits         []Hit  `json:"hits,omitempty"`
}

type Sheet struct {
	Number int
	Hidden bool
}

type Search struct {
	text     []byte
	contains bool
	limit    int
	shared   []bool
	out      Report
}

// Valid checks the search term and output limit without reading a file.
func (q Query) Valid() bool {
	return len(q.Text) > 0 && len(q.Text) <= MaxText && utf8.ValidString(q.Text) && strings.IndexByte(q.Text, 0) < 0 && q.Limit >= 1 && q.Limit <= MaxHits
}
func New(q Query) (*Search, error) {
	if !q.Valid() {
		return nil, c.ErrRange
	}
	return &Search{text: []byte(q.Text), contains: q.Contains, limit: q.Limit}, nil
}

// Order is set by the workbook, never by local stream order.
func (s *Search) Tab(hidden bool) Sheet {
	s.out.Sheets++
	if hidden {
		s.out.HiddenSheets++
	}
	return Sheet{s.out.Sheets, hidden}
}
func (s *Search) matches(b []byte) bool {
	if s.contains {
		return bytes.Contains(b, s.text)
	}
	return bytes.Equal(b, s.text)
}

// Store only whether each shared string matches. An unreferenced
// string is never an occurrence. Do not retain the input slice.
func (s *Search) Shared(b []byte) { s.shared = append(s.shared, s.matches(b)) }
func (s *Search) Reference(tab Sheet, row, col, index int) bool {
	if index < 0 || index >= len(s.shared) {
		return false
	}
	s.observe(tab, row, col, s.shared[index])
	return true
}
func (s *Search) Inline(tab Sheet, row, col int, b []byte) { s.observe(tab, row, col, s.matches(b)) }
func compare(a, b Hit) int {
	return cmp.Or(cmp.Compare(a.Sheet, b.Sheet), cmp.Compare(a.Row, b.Row), cmp.Compare(a.Column, b.Column))
}
func (s *Search) observe(tab Sheet, row, col int, matched bool) {
	if tab.Hidden {
		return
	}
	r := &s.out
	r.TextCells++
	if !matched {
		return
	}
	r.Matches++
	h := Hit{tab.Number, row, col}
	if len(r.Hits) == s.limit && compare(r.Hits[len(r.Hits)-1], h) <= 0 {
		return
	}
	i, _ := slices.BinarySearchFunc(r.Hits, h, compare)
	if len(r.Hits) < s.limit {
		r.Hits = append(r.Hits, Hit{})
	}
	copy(r.Hits[i+1:], r.Hits[i:])
	r.Hits[i] = h
}

func (s *Search) Complete(codec string, sheets, cells int) (Report, error) {
	r := s.out
	if codec == "" || sheets < 1 || sheets != r.Sheets || r.HiddenSheets >= sheets || cells < r.TextCells || cells < 1 {
		return Report{}, ErrWorkbook
	}
	r.Format, r.Cells = codec, cells
	r.Truncated = r.Matches > len(r.Hits)
	return r, nil
}
