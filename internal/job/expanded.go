package job

import (
	"encoding/json"
	"strings"

	"github.com/zorrozou/dre/internal/carve"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/policy"
	"github.com/zorrozou/dre/internal/safefs"
)

// The default remains unchanged. Larger snapshots require a plan that
// explicitly names the budget, including when Query runs without a source.
func validCapacity(p c.PlanSpec, id string) bool {
	b := p.Request.Budget
	if !b.ValidCheckpoint() {
		return false
	}
	tagged := strings.Contains(p.Algorithm, c.CheckpointVersion)
	if b.CheckpointBytes == 0 {
		return !tagged
	}
	return tagged && p.ID == id && policy.BoundPlan(p, c.Grant{PlanID: id})
}
func extended(st *State) bool {
	return st.Plan.Request.Budget.CheckpointLimit() > MaxState && len(st.Report.Candidates) >= candidatePage
}

// The three row families share the same on-disk encodings used during
// validation and publication. The header and any single page still fit the
// legacy maximum even when the aggregate grant is larger.
type expandedState struct {
	Version    int       `json:"version"`
	Markers    pageRef   `json:"markers"`
	Candidates []pageRef `json:"candidates"`
	Receipts   []pageRef `json:"receipts,omitempty"`
	Trimmed    []pageRef `json:"trimmed,omitempty"`
	Tail       State     `json:"tail"`
}
type expandedCache struct {
	candidates, receipts, trimmed PageWriter
}

func (p *PageWriter) commitExpanded(st *State) error {
	if p.store.lock == nil {
		return c.ErrGrant
	}
	limit := st.Plan.Request.Budget.CheckpointLimit()
	if p.expanded == nil {
		if !validCapacity(st.Plan, st.Plan.ID) || !extended(st) {
			return c.ErrCorrupt
		}
		ref, e := p.store.page(frozen{Job: st.Plan.ID, Markers: st.Markers}, MaxState)
		if e != nil {
			return e
		}
		p.catalog = ref
		child := PageWriter{store: p.store, state: st}
		p.expanded = &expandedCache{child, child, child}
	}
	cache := p.expanded
	v := expandedState{Version: 1, Markers: p.catalog, Tail: *st}
	v.Tail.Markers = carve.Markers{}
	a, b := &st.Report, &v.Tail.Report
	if len(a.Candidates) != a.Summary.Candidates || len(a.Receipts) != a.Summary.Delivered || len(a.Trimmed) != a.Summary.TrimFiles {
		return c.ErrCorrupt
	}
	var e error
	// Count previously sealed data even when no new page is needed.
	used := p.catalog.Size
	b.Candidates, v.Candidates, e = partition(&cache.candidates, a.Candidates, candidatePage, &used)
	if e != nil {
		return e
	}
	b.Receipts, v.Receipts, e = partition(&cache.receipts, a.Receipts, perPage, &used)
	if e != nil {
		return e
	}
	b.Trimmed, v.Trimmed, e = partition(&cache.trimmed, a.Trimmed, perPage, &used)
	if e != nil {
		return e
	}
	body, e := json.Marshal(v)
	if e != nil {
		return e
	}
	doc, e := json.Marshal(document{Digest: checksum(body), Expanded: body})
	if e != nil {
		return e
	}
	if len(doc) > MaxState || len(doc) > limit-used {
		return errInline
	}
	return safefs.Replace(p.store.root, stateName, doc)
}
func partition[T any](p *PageWriter, all []T, width int, prior *int) ([]T, []pageRef, error) {
	// Each stream has its own list and byte total. Temporarily count the
	// prefix against this seal, so it cannot consume the other streams' space.
	p.used += *prior
	tail, e := sealRows(p, all, width)
	total := p.used
	p.used -= *prior
	*prior = total
	return tail, p.pages, e
}
func validParts(refs []pageRef, n, total, width, maxRows int, remain *int) bool {
	if n < 0 || n >= width || total < 0 || total > maxRows || total != width*len(refs)+n {
		return false
	}
	for _, ref := range refs {
		if !ref.valid(min(MaxState, *remain)) {
			return false
		}
		*remain -= ref.Size
	}
	return true
}
func (s *Store) restoreExpanded(id string, body []byte, header int) (*State, error) {
	var v expandedState
	if json.Unmarshal(body, &v) != nil || v.Version != 1 || header < 1 || header > MaxState {
		return nil, c.ErrCorrupt
	}
	st := &v.Tail
	r := &st.Report
	q := st.Plan.Request.Budget
	if !validCapacity(st.Plan, id) || q.CheckpointLimit() <= MaxState || st.Report.Summary.JobID != id ||
		len(st.Markers.Groups) != 0 || len(st.Markers.Gaps) != 0 || len(v.Candidates) == 0 {
		return nil, c.ErrCorrupt
	}
	budget := q.CheckpointLimit() - header
	if !v.Markers.valid(min(MaxState, budget)) {
		return nil, c.ErrCorrupt
	}
	budget -= v.Markers.Size
	remain := budget
	if !validParts(v.Candidates, len(r.Candidates), r.Summary.Candidates, candidatePage, min(policy.MaxCandidates, q.Candidates), &remain) ||
		!validParts(v.Receipts, len(r.Receipts), r.Summary.Delivered, perPage, c.MaxCheckpointBytes/64, &remain) ||
		!validParts(v.Trimmed, len(r.Trimmed), r.Summary.TrimFiles, perPage, c.MaxCheckpointBytes/64, &remain) {
		return nil, c.ErrCorrupt
	}
	data, e := v.Markers.read(s.root, MaxState)
	if e != nil {
		return nil, badPage(e)
	}
	var base frozen
	if json.Unmarshal(data, &base) != nil || base.Job != id || base.Candidates != nil {
		return nil, c.ErrCorrupt
	}
	st.Markers = base.Markers
	r.Candidates, e = readRows(s, id, v.Candidates, budget, candidatePage, r.Candidates)
	if e != nil {
		return nil, e
	}
	r.Receipts, e = readRows(s, id, v.Receipts, budget, perPage, r.Receipts)
	if e != nil {
		return nil, e
	}
	r.Trimmed, e = readRows(s, id, v.Trimmed, budget, perPage, r.Trimmed)
	if e != nil {
		return nil, e
	}
	for _, a := range r.Candidates {
		if !safefs.Name(a.ID) || a.Driver == "" {
			return nil, c.ErrCorrupt
		}
	}
	for _, list := range [][]c.Receipt{r.Receipts, r.Trimmed} {
		for _, a := range list {
			if !safefs.Name(a.CandidateID) || !a.Verified || !safefs.OutputName(a.File) || !ValidID(a.SHA256) {
				return nil, c.ErrCorrupt
			}
		}
	}
	return st, nil
}
