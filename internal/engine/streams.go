package engine

import (
	"slices"

	"github.com/zorrozou/dre/internal/carve"
	"github.com/zorrozou/dre/internal/catalog"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
	"github.com/zorrozou/dre/pkg/filecheck"
)

// Checking the logical body is independent from raw carving. The job has
// already decided which versions, directories and digests may be delivered.
// Never use a check to add a new candidate or modify that decision.
func checkable(q c.Request, a *c.Candidate) bool {
	return len(q.StreamFormats) > 0 && a.File != nil && a.File.Size > 0 && a.File.Unresolved == "" &&
		(a.Disposition == "mapped" || a.Disposition == "fragments" && q.AllowPartial) &&
		catalog.Allowed(q, *a.File) && q.Selects(*a)
}

// Validate saved coordinates before resuming the next logical file. Body
// evidence is never trusted by export, which re-reads from the original runs.
func (x *run) verifyStreams(final bool) error {
	st := x.state
	q, r := st.Plan.Request, &st.Report
	count := st.StreamCursor
	if count < 0 || count > len(r.Candidates) || len(q.StreamFormats) == 0 && count != 0 || final && len(q.StreamFormats) > 0 && count != len(r.Candidates) {
		return c.ErrCorrupt
	}
	objects, results := 0, 0
	for i := range r.Candidates {
		a := &r.Candidates[i]
		expected := i < count && checkable(q, a)
		if (a.Stream != nil) != expected {
			return c.ErrCorrupt
		}
		if !expected {
			continue
		}
		s := a.Stream
		if !s.Range.Valid() || s.Range != a.Region || s.Range.Offset != 0 || s.Range.Length != a.File.Size || s.Markers < 0 || s.Markers > q.Budget.Candidates*4 {
			return c.ErrCorrupt
		}
		var gaps []c.Span
		for _, p := range a.Content {
			switch p.State {
			case c.Missing, c.Unreadable, c.Inferred:
				gaps = carve.AddGap(gaps, p.Span)
			}
		}
		if !slices.Equal(gaps, s.Gaps) || s.Markers == 0 && len(s.Records) > 0 {
			return c.ErrCorrupt
		}
		index, e := validate.IndexLosses(s.Range, s.Gaps)
		if e != nil || index.Readable(s.Range) != a.Readable {
			return c.ErrCorrupt
		}
		for _, m := range s.Records {
			if !slices.Contains(q.StreamFormats, m.Driver) || !s.Range.Contains(m.Region) || m.Anchor < 0 || m.Anchor >= m.Region.Length || m.Readable != index.Readable(m.Region) {
				return c.ErrCorrupt
			}
			match := validate.Match{Result: m.Result}
			if m.Grade != match.Grade(m.Region.Length, m.Readable, m.Grade == "ambiguous") || m.Revision < 0 || m.Revision > 0 && (!match.Bounded() || m.Grade == "ambiguous") {
				return c.ErrCorrupt
			}
		}
		objects++
		results += len(s.Records)
	}
	if objects != r.Summary.StreamsChecked || results != r.Summary.StreamRecords || results > q.Budget.Candidates {
		return c.ErrCorrupt
	}
	return nil
}

func (x *run) streams() error {
	st := x.state
	q, r := st.Plan.Request, &st.Report
	if len(q.StreamFormats) == 0 {
		return nil
	}
	if err := x.verifyStreams(false); err != nil {
		return err
	}
	if len(r.Receipts) > 0 || st.Pending != nil || st.Staging != nil || st.Cleanup != "" {
		return c.ErrCorrupt
	}
	if err := verifySelection(st.Plan, r); err != nil {
		return err
	}
	if err := checkDigests(q, r, true); err != nil {
		return err
	}
	vol, err := catalog.Volume(x.view)
	if err != nil {
		return err
	}
	opts := filecheck.Options{Rules: q.StreamRules, Formats: q.StreamFormats, MaxBytes: q.MaxRecord, MaxExpanded: q.MaxExpanded, MaxRecords: q.Budget.Candidates}
	if slices.Contains(q.StreamFormats, "translog-hint") {
		opts.HintBlockSize = q.HintBlockSize
	}
	if slices.Contains(q.StreamFormats, "text") {
		opts.TextBlockSize, opts.TextMinScore = q.TextBlockSize, q.TextMinScore
	}
	r.Summary.Status = "validating"
	since := 0
	for st.StreamCursor < len(r.Candidates) {
		if e := x.ctx.Err(); e != nil {
			return e
		}
		a := &r.Candidates[st.StreamCursor]
		if checkable(q, a) {
			view, e := vol.MapObjectLimit(a.ID, *a.File, q.MaxExpanded)
			if e != nil {
				return e
			}
			result, e := filecheck.Scan(x.ctx, view, opts)
			if e != nil {
				return e
			}
			if len(result.Records) > q.Budget.Candidates-r.Summary.StreamRecords {
				return limitStreams
			}
			a.Stream = &result
			r.Summary.StreamRecords += len(result.Records)
			r.Summary.StreamsChecked++
			since++
		}
		st.StreamCursor++
		if since == 32 || since > 0 && st.StreamCursor == len(r.Candidates) {
			if e := x.file.Check(); e != nil {
				return e
			}
			if e := x.save("stream-batch"); e != nil {
				return e
			}
			since = 0
		}
	}
	return nil
}
