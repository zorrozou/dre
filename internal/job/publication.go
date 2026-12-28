package job

import (
	"encoding/json"
	"errors"
	"os"

	"github.com/zorrozou/dre/internal/carve"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/safefs"
)

// Default-capacity plans use pages only for append-only passes.
// Explicitly enlarged plans can also retain pages in completed reports.
const (
	minPublication = 128
	perPage        = 32
)

type frozen struct {
	Job        string        `json:"job"`
	Markers    carve.Markers `json:"markers"`
	Candidates []c.Candidate `json:"candidates"`
}
type sealedRows[T any] struct {
	Job     string `json:"job"`
	First   int    `json:"first"`
	Entries []T    `json:"entries"`
}
type progress struct {
	Version int       `json:"version"`
	Catalog pageRef   `json:"catalog"`
	Pages   []pageRef `json:"pages,omitempty"`
	Tail    State     `json:"tail"`
}

// A PageWriter is owned by one append-only pass. In validation we append
// candidates to a fixed set of markers. During publication both are fixed,
// and we instead append ordinary receipts. Other fields stay in the tail.
type PageWriter struct {
	expanded   *expandedCache
	store      *Store
	state      *State
	validating bool
	catalog    pageRef
	pages      []pageRef
	used       int
	count      int
	appended   int
	checked    int
	disabled   bool
}

const minValidation = 2048
const candidatePage = 128

func (s *Store) BeginPublication(st *State) *PageWriter {
	if st.Phase != "export" || len(st.Report.Candidates) < minPublication || st.Plan.Request.ReportOnly || st.Plan.Request.ListOnly {
		return nil
	}
	return &PageWriter{store: s, state: st, count: len(st.Report.Candidates)}
}
func (s *Store) BeginValidation(st *State) *PageWriter {
	n := st.Markers.Headers()
	if st.Phase != "validate" || n < minValidation {
		return nil
	}
	return &PageWriter{store: s, state: st, count: n, validating: true}
}
func validValidationState(st *State) bool {
	s := &st.Report.Summary
	return st.Phase == "validate" && st.Batch == nil && st.Pending == nil && st.Staging == nil && st.Cleanup == "" &&
		st.StreamCursor == 0 && s.Delivered == 0 && s.Written == 0 && s.RawFiles == 0 && s.TrimFiles == 0 &&
		len(st.Report.Receipts) == 0 && len(st.Report.Trimmed) == 0 && len(st.Report.Filesystems) == 0
}
func (p *PageWriter) Save(st *State) error {
	if p.store.lock == nil {
		return c.ErrGrant
	}
	if st != p.state || len(st.Report.Candidates) != st.Report.Summary.Candidates {
		return c.ErrCorrupt
	}
	if p.validating {
		if !validValidationState(st) || p.count != st.Markers.Headers() || p.checked > st.Checked || st.Checked > p.count {
			return c.ErrCorrupt
		}
		p.checked = st.Checked
	} else if st.Phase != "export" || len(st.Report.Candidates) != p.count || st.Report.Summary.Delivered != len(st.Report.Receipts) {
		return c.ErrCorrupt
	}
	if !p.disabled {
		e := p.commit(st)
		if !errors.Is(e, errInline) {
			return e
		}
		p.disabled = true
	}
	return p.store.inline(st)
}

func sealRows[T any](p *PageWriter, all []T, width int) ([]T, error) {
	if len(all) < p.appended {
		return nil, c.ErrCorrupt
	}
	first := len(p.pages) * width
	for len(all)-first >= width {
		a := sealedRows[T]{p.state.Plan.ID, first, all[first : first+width]}
		ref, e := p.store.page(a, min(MaxState, p.state.Plan.Request.Budget.CheckpointLimit()-p.used))
		if e != nil {
			return nil, e
		}
		p.pages = append(p.pages, ref)
		p.used += ref.Size
		first += width
	}
	p.appended = len(all)
	return all[first:], nil
}
func (p *PageWriter) commit(st *State) error {
	if !p.validating && extended(st) {
		return p.commitExpanded(st)
	}
	if p.catalog.Size == 0 {
		base := frozen{st.Plan.ID, st.Markers, st.Report.Candidates}
		if p.validating {
			base.Candidates = nil
		}
		ref, e := p.store.page(base, MaxState)
		if e != nil {
			return e
		}
		p.catalog = ref
		p.used = ref.Size
	}
	v := progress{Version: 1, Catalog: p.catalog, Tail: *st}
	v.Tail.Markers = carve.Markers{}
	v.Tail.Report.Candidates = nil
	var e error
	if p.validating {
		v.Tail.Report.Candidates, e = sealRows(p, st.Report.Candidates, candidatePage)
	} else {
		v.Tail.Report.Receipts, e = sealRows(p, st.Report.Receipts, perPage)
	}
	if e != nil {
		return e
	}
	v.Pages = p.pages
	body, e := json.Marshal(v)
	if e != nil {
		return e
	}
	doc := document{Digest: checksum(body)}
	if p.validating {
		doc.Validation = body
	} else {
		doc.Publication = body
	}
	b, e := json.Marshal(doc)
	if e != nil {
		return e
	}
	if len(b) > MaxState || len(b) > st.Plan.Request.Budget.CheckpointLimit()-p.used {
		return errInline
	}
	return safefs.Replace(p.store.root, stateName, b)
}

func readRows[T any](s *Store, id string, refs []pageRef, budget, width int, tail []T) ([]T, error) {
	if len(refs) == 0 {
		return tail, nil
	}
	all := make([]T, 0, len(refs)*width+len(tail))
	for _, p := range refs {
		b, e := p.read(s.root, min(budget, MaxState))
		if e != nil {
			return nil, badPage(e)
		}
		var a sealedRows[T]
		if json.Unmarshal(b, &a) != nil || a.Job != id || a.First != len(all) || len(a.Entries) != width {
			return nil, c.ErrCorrupt
		}
		all = append(all, a.Entries...)
		budget -= p.Size
	}
	return append(all, tail...), nil
}
func (s *Store) restoreValidation(id string, body []byte, budget int) (*State, error) {
	var v progress
	if json.Unmarshal(body, &v) != nil || v.Version != 1 || !v.Catalog.valid(budget) {
		return nil, c.ErrCorrupt
	}
	st := &v.Tail
	if !validCapacity(st.Plan, id) {
		return nil, c.ErrCorrupt
	}
	budget += st.Plan.Request.Budget.CheckpointLimit() - MaxState
	r := &st.Report
	if st.Plan.ID != id || !validValidationState(st) || len(st.Markers.Groups) != 0 || len(st.Markers.Gaps) != 0 ||
		len(r.Candidates) >= candidatePage || r.Summary.Candidates != len(v.Pages)*candidatePage+len(r.Candidates) ||
		r.Summary.Candidates > st.Plan.Request.Budget.Candidates || r.Summary.Candidates > MaxState/64 {
		return nil, c.ErrCorrupt
	}
	b, e := v.Catalog.read(s.root, min(budget, MaxState))
	if e != nil {
		return nil, badPage(e)
	}
	var a frozen
	if json.Unmarshal(b, &a) != nil || a.Job != id || a.Candidates != nil || a.Markers.Headers() < minValidation || st.Checked < 1 || st.Checked > a.Markers.Headers() {
		return nil, c.ErrCorrupt
	}
	st.Markers = a.Markers
	r.Candidates, e = readRows(s, id, v.Pages, budget-v.Catalog.Size, candidatePage, r.Candidates)
	if e != nil {
		return nil, e
	}
	return st, nil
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
	r.Receipts, e = readRows(s, id, v.Pages, budget-v.Catalog.Size, perPage, r.Receipts)
	if e != nil {
		return nil, e
	}
	return st, nil
}
func badPage(err error) error {
	if errors.Is(err, os.ErrNotExist) {
		return c.ErrCorrupt
	}
	return err
}
