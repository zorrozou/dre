package job

import (
	"fmt"
	"github.com/zorrozou/dre/internal/catalog"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/safefs"
	"strings"
)

// Batch is either an ordered set of reservations (discard/recompute)
// or a set of closed temporary files (verify/promote in order). Its
// entries never include a file for which publication has begun.
type Batch struct {
	Ready bool      `json:"ready,omitempty"`
	Items []Pending `json:"items"`
}

// No I/O on filenames found in the checkpoint here. The engine also
// reconstructs the exact next parts before opening any temporary file.
func (st *State) ValidBatch() bool {
	q := st.Plan.Request
	r := &st.Report
	b := st.Batch
	if q.PortableNames != strings.Contains(st.Plan.Algorithm, c.PortableNamesVersion) || q.PortableNames && (!q.ValidNameScope() || len(st.Plan.Filesystems) == 0) {
		return false
	}
	// Reject inconsistent labels as part of loading a finished delivery.
	// A failed resume must not turn a malformed label into a new stop record.
	if q.PortableNames && !q.ReportOnly && st.Phase == "done" && !st.ValidReceiptOrder() {
		return false
	}
	if q.JoinFragments != strings.Contains(st.Plan.Algorithm, c.JoinVersion) || q.JoinFragments && !q.ValidJoinScope() {
		return false
	}
	if q.Jobs < 0 || q.Jobs > c.MaxExportWorkers || (q.Jobs > 0) != strings.Contains(st.Plan.Algorithm, c.ExportVersion) || q.ExportWidth() != r.Summary.ExportWorkers {
		return false
	}
	if b == nil {
		return true
	}
	if st.Phase != "export" || st.Staging != nil || q.ExportWidth() < 2 || len(b.Items) == 0 || len(b.Items) > q.ExportWidth() || r.Summary.Delivered != len(r.Receipts) || r.Summary.Written < 0 ||
		!b.Ready && (st.Pending != nil || st.Cleanup != "") || st.Pending != nil && len(b.Items) >= q.ExportWidth() || r.Summary.TrimFiles != 0 || r.Summary.RawFiles != 0 {
		return false
	}
	ids := map[string]bool{}
	files := map[string]bool{}
	tmp := map[string]bool{st.Cleanup: true}
	objects := map[string]bool{}
	for i := range r.Candidates {
		ids[r.Candidates[i].ID] = true
	}
	var written int64
	for _, a := range r.Receipts {
		if files[a.File] || a.Logical.Length < 0 || a.Logical.Length > r.Summary.Written-written {
			return false
		}
		written += a.Logical.Length
		files[a.File] = true
	}
	if written != r.Summary.Written {
		return false
	}
	left := q.Budget.WriteBytes
	if left > 0 {
		if r.Summary.Written > left {
			return false
		}
		left -= r.Summary.Written
	}
	check := func(item Pending, ready bool) bool {
		a := item.Receipt
		if !ids[a.CandidateID] || !safefs.OutputName(a.File) || files[a.File] || a.Verified || a.Logical.Length < 0 || a.Logical.Offset < 0 ||
			a.Logical != (c.Span{}) && !a.Logical.Valid() || a.AssumedZero < 0 || a.AssumedZero > a.Logical.Length ||
			a.LimitedFrom != 0 && (!q.CopyToLimit || a.LimitedFrom <= a.Logical.Length) ||
			ready && !ValidID(a.SHA256) || !ready && a.SHA256 != "" || item.Object == "" || objects[item.Object] || tmp[item.Temp] ||
			!safefs.Name(item.Temp) || !strings.HasPrefix(item.Temp, ".dre-") || !strings.HasSuffix(item.Temp, ".tmp") {
			return false
		}
		if q.Budget.WriteBytes > 0 {
			if a.Logical.Length > left {
				return false
			}
			left -= a.Logical.Length
		}
		files[a.File] = true
		objects[item.Object] = true
		tmp[item.Temp] = true
		return true
	}
	if st.Pending != nil && !check(*st.Pending, true) {
		return false
	}
	for _, a := range b.Items {
		if !check(a, b.Ready) {
			return false
		}
	}
	return st.validOrder(false)
}

// ValidReceiptOrder validates every expected ordinary output, including
// its deterministic name, before an offline audit opens the first file.
func (st *State) ValidReceiptOrder() bool {
	return st.Phase == "done" && st.Batch == nil && st.Staging == nil && st.Pending == nil && st.Cleanup == "" && st.validOrder(true)
}

// Verify the ordered prefix in memory even for queries, including
// individual fragments of the same object. The publisher additionally
// rebuilds Views and checks source identities on resume.
func (st *State) validOrder(complete bool) bool {
	q := st.Plan.Request
	r := &st.Report
	index := 0
	shift := len(r.Receipts)
	end := shift
	if st.Batch != nil {
		end += len(st.Batch.Items)
	}
	if st.Pending != nil {
		end++
	}
	next := func(u CopyUnit, zeros int64, expected string) bool {
		if index >= end {
			return false
		}
		var a c.Receipt
		published := index < shift
		if published {
			a = r.Receipts[index]
		} else if index == shift && st.Pending != nil {
			a = st.Pending.Receipt
		} else {
			k := index - shift
			if st.Pending != nil {
				k--
			}
			a = st.Batch.Items[k].Receipt
		}
		index++
		return a.Verified == published && (!published || ValidID(a.SHA256)) && a.CandidateID == u.ID && a.File == u.Name && a.Logical == u.Logical && a.LimitedFrom == u.CutFrom && a.AssumedZero == zeros && (expected == "" || a.SHA256 == "" && !published || a.SHA256 == expected)
	}
	if q.CopyToLimit {
		plan, e := BuildCopyPlan(q, r.Candidates)
		if e != nil || r.Summary.CopyLimit == nil || plan.Summary != *r.Summary.CopyLimit || end > len(plan.Units) || complete && end != len(plan.Units) {
			return false
		}
		for _, u := range plan.Units[:end] {
			if !next(u, 0, "") {
				return false
			}
		}
		return true
	}
	for i := range r.Candidates {
		if index == end && !complete {
			return true
		}
		x := &r.Candidates[i]
		if x.SelectionExcluded || x.Disposition == "withheld" || x.NestedReportOnly || x.Correlation != nil && x.Correlation.DeliverVia != "" && x.Correlation.DeliverVia != x.ID {
			continue
		}
		if !q.Selects(*x) || !catalog.ValidPrefix(q.CarveFilter, x) || x.File != nil && !catalog.Allowed(q, *x.File) {
			return false
		}
		u := CopyUnit{ID: x.ID, Name: catalog.WholeName(q, x), Logical: c.Span{Length: x.Region.Length}}
		switch x.Disposition {
		case "complete", "mapped":
			if x.Readable != x.Region.Length || x.File == nil && (x.Disposition != "complete" || !x.CarvedWhole()) || x.File != nil && (x.Disposition != "mapped" || x.Grade != "mapped" || x.File.Fragment != nil) || !next(u, 0, x.CheckedSHA256) {
				return false
			}
		case "hypothesis":
			u.Name = x.ID + ".hypothesis.bin"
			if !catalog.ValidHypothesis(q, *x) || !next(u, x.AssumedZero, x.HypothesisSHA256) {
				return false
			}
		case "fragments":
			if !q.AllowPartial || x.Grade != "partial" {
				return false
			}
			var base int64
			if x.File != nil && x.File.Fragment != nil {
				base = x.File.Fragment.Offset
			}
			spans, e := catalog.FragmentRanges(x, base, q.JoinFragments)
			if e != nil {
				return false
			}
			for _, w := range spans {
				if index == end && !complete {
					return true
				}
				u.Name = fmt.Sprintf("%s.at-%016x.part", x.ID, w.Offset)
				u.Logical = w
				if !next(u, 0, "") {
					return false
				}
			}
		default:
			return false
		}
	}
	return index == end
}
