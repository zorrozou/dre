package xlsx

import "github.com/zorrozou/dre/internal/validate/cells"

// In search mode process workbook, relationship and shared string
// parts before worksheets. The ZIP checker validates all members even
// when the requested number of matches has been reached.
type lookup struct {
	query  *cells.Search
	tabs   map[string]cells.Sheet
	byPart map[string]cells.Sheet
	tab    cells.Sheet
	text   []byte
}

func (p *Probe) Search(q *cells.Search) {
	p.find = &lookup{query: q, tabs: make(map[string]cells.Sheet)}
}
func (p *Probe) WorksheetPart(at int64) bool { return sheetPath(p.needed[at].name) }
func (p *Probe) selectTab(name string) bool {
	s := p.find
	if s.byPart == nil {
		s.byPart = make(map[string]cells.Sheet)
		for id, tab := range s.tabs {
			target := p.fromBook[id]
			if target == "" || s.byPart[target].Number != 0 {
				return false
			}
			s.byPart[target] = tab
		}
	}
	s.tab = s.byPart[name]
	return s.tab.Number != 0
}
