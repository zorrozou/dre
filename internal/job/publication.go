package job

import (
	"encoding/json"
	"errors"
	"os"

	"github.com/zorrozou/dre/internal/carve"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/safefs"
)

// Activation is deliberately restricted to the append-only output loop.
// Earlier discovery and all completed reports keep the inline encoding.
const (
	minPublication = 128
	perPage        = 32
)

type frozen struct {
	Job        string        `json:"job"`
	Markers    carve.Markers `json:"markers"`
	Candidates []c.Candidate `json:"candidates"`
}
type sealedReceipts struct {
	Job     string      `json:"job"`
	First   int         `json:"first"`
	Entries []c.Receipt `json:"entries"`
}
type progress struct {
	Version int       `json:"version"`
	Catalog pageRef   `json:"catalog"`
	Pages   []pageRef `json:"pages,omitempty"`
	Tail    State     `json:"tail"`
}

// Publication is a single in-memory writer for one export loop. After all
// selection/validation passes, the catalog and markers are immutable. Only
// complete pages of the append-only ordinary receipt list are reused.
// The current batch, staging, cleanup, raw and trim receipts remain inline.
type Publication struct {
	store     *Store
	state     *State
	catalog   pageRef
	pages     []pageRef
	used      int
	count     int
	delivered int
	disabled  bool
}

func (s *Store) BeginPublication(st *State) *Publication {
	if st.Phase != "export" || len(st.Report.Candidates) < minPublication || st.Plan.Request.ReportOnly || st.Plan.Request.ListOnly {
		return nil
	}
	return &Publication{store: s, state: st, count: len(st.Report.Candidates)}
}
func (p *Publication) Save(st *State) error {
	if st != p.state || st.Phase != "export" || len(st.Report.Candidates) != p.count || st.Report.Summary.Candidates != p.count ||
		len(st.Report.Receipts) < p.delivered || st.Report.Summary.Delivered != len(st.Report.Receipts) {
		return c.ErrCorrupt
	}
	if p.store.lock == nil {
		return c.ErrGrant
	}
	if !p.disabled {
		e := p.commit(st)
		if !errors.Is(e, errInline) {
			return e
		}
		p.disabled = true
	}
	return p.store.Save(st)
}
func (p *Publication) commit(st *State) error {
	if p.catalog.Size == 0 {
		ref, e := p.store.page(frozen{st.Plan.ID, st.Markers, st.Report.Candidates}, MaxState)
		if e != nil {
			return e
		}
		p.catalog = ref
		p.used = ref.Size
	}
	all := st.Report.Receipts
	first := len(p.pages) * perPage
	for len(all)-first >= perPage {
		ref, e := p.store.page(sealedReceipts{st.Plan.ID, first, all[first : first+perPage]}, MaxState-p.used)
		if e != nil {
			return e
		}
		p.pages = append(p.pages, ref)
		p.used += ref.Size
		first += perPage
	}
	p.delivered = len(all)
	v := progress{Version: 1, Catalog: p.catalog, Pages: p.pages, Tail: *st}
	v.Tail.Markers = carve.Markers{}
	v.Tail.Report.Candidates = nil
	v.Tail.Report.Receipts = all[first:]
	body, e := json.Marshal(v)
	if e != nil {
		return e
	}
	doc, e := json.Marshal(document{Digest: checksum(body), Publication: body})
	if e != nil {
		return e
	}
	if len(doc) > MaxState-p.used {
		return errInline
	}
	return safefs.Replace(p.store.root, stateName, doc)
}

func (s *Store) restorePublication(id string, body []byte, budget int) (*State, error) {
	var v progress
	if json.Unmarshal(body, &v) != nil || v.Version != 1 || !v.Catalog.valid(budget) {
		return nil, c.ErrCorrupt
	}
	st := &v.Tail
	r := &st.Report
	if st.Plan.ID != id || st.Phase != "export" || st.Plan.Request.ReportOnly || st.Plan.Request.ListOnly ||
		r.Candidates != nil || len(st.Markers.Groups) != 0 || len(st.Markers.Gaps) != 0 ||
		len(r.Receipts) >= perPage || r.Summary.Delivered != len(v.Pages)*perPage+len(r.Receipts) ||
		r.Summary.Candidates < minPublication || r.Summary.Candidates > st.Plan.Request.Budget.Candidates ||
		r.Summary.Delivered > MaxState/64 {
		return nil, c.ErrCorrupt
	}
	raw, e := v.Catalog.read(s.root, budget)
	if e != nil {
		return nil, badPage(e)
	}
	var base frozen
	if json.Unmarshal(raw, &base) != nil || base.Job != id || len(base.Candidates) != r.Summary.Candidates {
		return nil, c.ErrCorrupt
	}
	st.Markers = base.Markers
	r.Candidates = base.Candidates
	budget -= v.Catalog.Size
	if len(v.Pages) != 0 {
		all := make([]c.Receipt, 0, r.Summary.Delivered)
		for _, p := range v.Pages {
			b, e := p.read(s.root, budget)
			if e != nil {
				return nil, badPage(e)
			}
			var a sealedReceipts
			if json.Unmarshal(b, &a) != nil || a.Job != id || a.First != len(all) || len(a.Entries) != perPage {
				return nil, c.ErrCorrupt
			}
			all = append(all, a.Entries...)
			budget -= p.Size
		}
		r.Receipts = append(all, r.Receipts...)
	}
	return st, nil
}
func badPage(err error) error {
	if errors.Is(err, os.ErrNotExist) {
		return c.ErrCorrupt
	}
	return err
}
