package carve

import (
	"context"
	"slices"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
	"github.com/zorrozou/dre/internal/validate"
)

// unseen returns the half-open range of trailer indices that would have
// been visible without the extra window. It never extends the source grant.
func unseen(ends []int64, start, last, limit, tail int64) (int, int) {
	if limit >= last-start || last-start < tail {
		return 0, 0
	}
	lo, _ := slices.BinarySearch(ends, max(start, start+limit-tail+1))
	hi, _ := slices.BinarySearch(ends, last-tail+1)
	return lo, hi
}

// Narrowing a search cannot certify a formerly uncertain first ending.
func deferBoundary(m *validate.Match) {
	if m.Bounded() || m.Result == "prefix" {
		m.Result = "unbounded"
		m.Reason = "unresolved trailer outside selected validation window; wider review needed"
		m.Revision = 0
	}
}

// A template searches only as far as the next header and its declared
// maximum. Markers outside that original scope are not competing ends.
func checkWindow(d driver.Driver, marks Group, at int64, w c.Span, q c.Request, limit int64, hits []validate.Match) error {
	for i := range hits {
		if _, e := hits[i].Region(w, at, limit); e != nil {
			return e
		}
	}
	if d.Footer == "" || d.Name == "lucene" || d.Name == "pdf" || limit >= q.MaxRecord {
		return nil
	}
	end := at + min(q.MaxRecord, w.End()-at)
	if j, _ := slices.BinarySearch(marks.Headers, at+1); j < len(marks.Headers) {
		end = min(end, marks.Headers[j])
	}
	for _, rule := range q.Rules {
		if "custom-"+rule.Name == d.Name {
			end = at + min(rule.Max, end-at)
			break
		}
	}
	lo, hi := unseen(marks.Footers, at, end, limit, int64(len(d.Footer)))
	if lo < hi {
		for i := range hits {
			deferBoundary(&hits[i])
		}
	}
	return nil
}

// Preserve independent adjacent records without treating every later
// trailer on the volume as a possible second end. Validate each remaining
// start once, within its own ceiling. A trailer has an owner only when a
// successful bounded check identifies the exact trailer and the nearest
// preceding header is the verified start. No extra source read is needed.
func indexWindow(ctx context.Context, v content.View, d driver.Driver, starts, ends []int64, q c.Request, original int64, prepared validate.Prepared) (validate.Prepared, error) {
	w := v.Descriptor().Read
	if q.MaxRecord >= original || q.MaxRecord >= w.Length || len(ends) == 0 || d.Name != "lucene" && d.Name != "pdf" {
		return prepared, nil
	}
	tail := int64(16)
	if d.Name == "pdf" {
		tail = 5
	}
	rows := make([][]validate.Match, len(starts))
	owner := make([]int64, len(ends))
	remaining := q.Budget.Candidates
	for i, at := range starts {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		var hits []validate.Match
		var e error
		if prepared != nil {
			hits, e = prepared(ctx, at)
		} else {
			hits, e = d.Check(ctx, v, at, ends, q)
		}
		if e != nil {
			return nil, e
		}
		if len(hits) > remaining {
			return nil, c.ErrBudget
		}
		remaining -= len(hits)
		rows[i] = hits
		if validate.Alternatives(hits) {
			continue
		}
		for _, m := range hits {
			if !m.Bounded() {
				continue
			}
			if _, e := m.Region(w, at, q.MaxRecord); e != nil {
				return nil, e
			}
			k, ok := slices.BinarySearch(ends, m.End-tail)
			if !ok && d.Name == "pdf" && k > 0 && m.End-tail-ends[k-1] <= 2 {
				k--
				ok = true
			}
			if ok && ends[k] >= at && (i+1 == len(starts) || ends[k] < starts[i+1]) {
				owner[k] = at + 1
			}
		}
	}
	// Owners of resolved trailers are ordered. Prefix counts also catch a
	// single unexplained trailer anywhere between two confirmed documents.
	unknown := make([]int, len(ends)+1)
	for i, n := range owner {
		unknown[i+1] = unknown[i]
		if n == 0 {
			unknown[i+1]++
		}
	}
	for i, at := range starts {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		hiByte := at + min(w.End()-at, original)
		lo, hi := unseen(ends, at, hiByte, q.MaxRecord, tail)
		if lo == hi {
			continue
		}
		for j := range rows[i] {
			m := &rows[i][j]
			if unknown[hi] != unknown[lo] || owner[lo]-1 < m.End {
				deferBoundary(m)
			}
		}
	}
	return func(ctx context.Context, at int64) ([]validate.Match, error) {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		i, ok := slices.BinarySearch(starts, at)
		if !ok {
			return nil, c.ErrCorrupt
		}
		return rows[i], nil
	}, nil
}
