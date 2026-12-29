package job

import (
	"fmt"
	"math"
	"strings"

	"github.com/zorrozou/dre/internal/catalog"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/policy"
	"github.com/zorrozou/dre/internal/safefs"
)

// These are logical output intervals, never a list of physical addresses
// to read. Export independently reconstructs the authorized views first.
type CopyUnit struct {
	Payload  int64
	ID, Name string
	Logical  c.Span
	CutFrom  int64
}

type CopyPlan struct {
	Summary c.CopyLimit
	Units   []CopyUnit
}

// BuildCopyPlan takes a prefix of the established delivery order. Empty
// files cost no payload. Once the first non-fitting part is reached,
// do not pick out later, smaller files or cross a gap to fill the quota.
func BuildCopyPlan(q c.Request, items []c.Candidate) (CopyPlan, error) {
	var out CopyPlan
	if !q.ValidCopyScope() {
		return out, c.ErrGrant
	}
	s := &out.Summary
	s.Limit = q.Budget.WriteBytes
	s.Payload.Limit = q.Budget.PayloadBytes
	stopped := false
	seen := make(map[string]bool, len(items))
	for i := range items {
		x := &items[i]
		if !safefs.Name(x.ID) || seen[x.ID] || !catalog.ValidPrefix(q.CarveFilter, x) {
			return out, c.ErrCorrupt
		}
		wanted := q.Selects(*x)
		if x.SelectionExcluded {
			if wanted || q.FromIndex == "" || len(q.CandidateIDs) == 0 {
				return out, c.ErrCorrupt
			}
		} else if !wanted {
			return out, c.ErrCorrupt
		}
		seen[x.ID] = true
		if x.SelectionExcluded || x.Disposition == "withheld" || x.NestedReportOnly || x.Correlation != nil && x.Correlation.DeliverVia != "" && x.Correlation.DeliverVia != x.ID {
			continue
		}
		if x.AssumedZero != 0 || x.HypothesisSHA256 != "" || x.CheckedSHA256 != "" || x.File != nil && !catalog.Allowed(q, *x.File) {
			return out, c.ErrGrant
		}
		var base int64
		if x.File != nil {
			if x.File.Size < 0 || x.File.Size != x.Region.Length || x.Region.Offset != 0 || catalog.HasAssumedZero(*x.File) {
				return out, c.ErrCorrupt
			}
			if span := x.File.Fragment; span != nil {
				if !span.Valid() || span.Length != x.Region.Length || x.Disposition != "fragments" {
					return out, c.ErrCorrupt
				}
				base = span.Offset
			}
		}
		var spans []c.Span
		switch x.Disposition {
		case "complete", "mapped":
			if x.Readable != x.Region.Length || x.File != nil && (x.Disposition != "mapped" || x.Grade != "mapped") || x.File == nil && (x.Disposition != "complete" || !x.CarvedWhole()) {
				return out, c.ErrCorrupt
			}
			spans = []c.Span{{Length: x.Region.Length}}
		case "fragments":
			if x.Grade != "partial" {
				return out, c.ErrCorrupt
			}
			var err error
			spans, err = catalog.FragmentRanges(x, base, q.JoinFragments)
			if err != nil {
				return out, err
			}
		default:
			return out, c.ErrCorrupt
		}
		var cursor payloadCursor
		if s.Payload.Limit > 0 {
			var err error
			cursor, err = newPayloadCursor(x)
			if err != nil {
				return out, err
			}
		}
		var count, end int64
		for _, v := range spans {
			n := v.Length
			if n < 0 || v.Offset < end || n > math.MaxInt64-s.EligibleBytes || n == 0 && x.Disposition == "fragments" {
				return out, c.ErrCorrupt
			}
			end = v.End()
			count += n
			s.EligibleBytes += n
			s.EligibleFiles++
			left := n
			if s.Limit > 0 {
				left = min(n, s.Limit-s.PlannedBytes)
			}
			u := CopyUnit{ID: x.ID, Name: catalog.WholeName(q, x), Logical: v}
			if s.Payload.Limit > 0 {
				cost, fit, used, err := cursor.prefix(c.Span{Offset: v.Offset - base, Length: n}, left, s.Payload.Limit-s.Payload.Planned)
				if err != nil {
					return out, err
				}
				s.Payload.Eligible += cost
				if !stopped {
					left = fit
					u.Payload = used
					s.Payload.Planned += used
					s.Payload.ZeroBytes += fit - used
				}
			}
			if stopped {
				continue
			}
			if x.Disposition == "fragments" {
				u.Name = fmt.Sprintf("%s.at-%016x.part", x.ID, v.Offset)
			}
			if n > left {
				stopped = true
				if left == 0 {
					continue
				}
				u.CutFrom = n
				u.Logical.Length = left
				u.Name = fmt.Sprintf("%s.at-%016x.limit.part", x.ID, v.Offset)
				s.CutCandidate = x.ID
				s.CutOffset = v.Offset
				s.CutFrom = n
				s.CutTo = left
			}
			s.PlannedBytes += u.Logical.Length
			out.Units = append(out.Units, u)
		}
		expected := x.Readable
		if x.PrefixLimit != nil {
			expected = x.PrefixLimit.Eligible
		}
		if count != expected || len(spans) == 0 {
			return out, c.ErrCorrupt
		}
	}
	s.PlannedFiles = len(out.Units)
	s.OmittedBytes = s.EligibleBytes - s.PlannedBytes
	s.Payload.Omitted = s.Payload.Eligible - s.Payload.Planned
	return out, nil
}

func (u CopyUnit) Matches(r c.Receipt, verified bool) bool {
	return r.CandidateID == u.ID && r.File == u.Name && r.Logical == u.Logical && r.LimitedFrom == u.CutFrom && r.AssumedZero == 0 && r.Verified == verified && ValidID(r.SHA256)
}

// Validate a checkpoint against the candidate order, including the next
// reserved name and any staged receipt. A byte counter alone is not proof.
func (st *State) ValidCopyState() bool {
	q := st.Plan.Request
	r := &st.Report
	s := &r.Summary
	if q.Budget.PayloadBytes < 0 || q.Budget.PayloadBytes > 0 && !q.CopyToLimit || (q.Budget.PayloadBytes > 0) != strings.Contains(st.Plan.Algorithm, c.PayloadVersion) {
		return false
	}
	if q.CopyToLimit && !policy.BoundPlan(st.Plan, c.Grant{PlanID: st.Plan.ID}) {
		return false
	}
	if q.CopyToLimit != strings.Contains(st.Plan.Algorithm, c.CopyLimitVersion) {
		return false
	}
	if !q.CopyToLimit {
		if s.CopyLimit != nil || st.Staging != nil && strings.HasSuffix(st.Staging.File, ".limit.part") {
			return false
		}
		bad := func(x c.Receipt) bool { return x.LimitedFrom != 0 || strings.HasSuffix(x.File, ".limit.part") }
		if st.Pending != nil && bad(st.Pending.Receipt) {
			return false
		}
		for _, list := range [][]c.Receipt{r.Receipts, r.Trimmed} {
			for _, v := range list {
				if bad(v) {
					return false
				}
			}
		}
		if r.RawFragments != nil {
			for _, v := range r.RawFragments.Receipts {
				if bad(v) {
					return false
				}
			}
		}
		return true
	}
	if !q.ValidCopyScope() || r.RawFragments != nil || len(r.Trimmed) > 0 || s.Written < 0 || q.Budget.WriteBytes > 0 && s.Written > q.Budget.WriteBytes || s.Delivered != len(r.Receipts) {
		return false
	}
	if s.CopyLimit == nil {
		return st.Pending == nil && st.Staging == nil && st.Cleanup == "" && len(r.Receipts) == 0 && s.Written == 0 && s.Preview == nil && (st.Phase != "done" || r.Layout != nil && r.Layout.Selected == nil)
	}
	if st.Phase != "export" && st.Phase != "done" || st.Pending != nil && st.Staging != nil {
		return false
	}
	plan, e := BuildCopyPlan(q, r.Candidates)
	if e != nil || plan.Summary != *s.CopyLimit || plan.Summary.OmittedBytes != 0 && s.Status == "completed" {
		return false
	}
	n := len(r.Receipts)
	if q.ReportOnly {
		p := s.Preview
		if p == nil {
			return st.Phase != "done" && n == 0 && s.Written == 0
		}
		return p.Files == plan.Summary.PlannedFiles && p.Written == plan.Summary.PlannedBytes && p.Fragments == plan.fragments(r.Candidates)
	}
	if n > len(plan.Units) || st.Phase == "done" && (n != len(plan.Units) || st.Cleanup != "") {
		return false
	}
	var written int64
	for i, v := range r.Receipts {
		if !plan.Units[i].Matches(v, true) {
			return false
		}
		written += v.Logical.Length
	}
	if written != s.Written {
		return false
	}
	if n == len(plan.Units) {
		return st.Pending == nil && st.Staging == nil
	}
	next := plan.Units[n]
	if st.Pending != nil && !next.Matches(st.Pending.Receipt, false) {
		return false
	}
	return st.Staging == nil || st.Staging.Candidate == next.ID && st.Staging.File == next.Name
}

func (p CopyPlan) fragments(items []c.Candidate) int {
	fragments := make(map[string]bool)
	for _, x := range items {
		if x.Disposition == "fragments" {
			fragments[x.ID] = true
		}
	}
	n := 0
	for _, u := range p.Units {
		if u.CutFrom > 0 || fragments[u.ID] {
			n++
		}
	}
	return n
}
