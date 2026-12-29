package dre

import (
	"context"

	"github.com/zorrozou/dre/internal/engine"
	"github.com/zorrozou/dre/internal/job"
	"github.com/zorrozou/dre/internal/policy"
)

// JobDiagnosis is a bounded, checkpoint-only handoff. Counts describe
// different evidence domains and must not be added into a success rate.
type JobDiagnosis struct {
	JobID            string             `json:"job_id"`
	Snapshot         string             `json:"snapshot"`
	Status           string             `json:"status"`
	Phase            string             `json:"phase"`
	Mode             string             `json:"mode"`
	Finished         bool               `json:"finished"`
	Next             string             `json:"next"`
	StopPhase        string             `json:"stop_phase,omitempty"`
	StopCode         string             `json:"stop_code,omitempty"`
	Publishing       bool               `json:"publication_in_progress,omitempty"`
	PendingFiles     int                `json:"pending_files,omitempty"`
	Headers          int                `json:"headers,omitempty"`
	Unchecked        int                `json:"unchecked_headers,omitempty"`
	Unscanned        int64              `json:"unscanned,omitempty"`
	ReadBytes        int64              `json:"read_bytes"`
	Candidates       int                `json:"candidates"`
	Whole            int                `json:"whole"`
	OutputFiles      int                `json:"output_files"`
	Written          int64              `json:"written"`
	SampleEligible   bool               `json:"sample_eligible,omitempty"`
	PreviewRemaining *int64             `json:"preview_remaining,omitempty"`
	Signals          []DiagnosticSignal `json:"signals"`
	Examples         []string           `json:"examples,omitempty"`
}

// DiagnosticSignal is one observation, never a cause inferred from a
// path or error string. Zero fields are omitted. Codes define the unit.
type DiagnosticSignal struct {
	Code  string `json:"code"`
	Count int    `json:"count,omitempty"`
	Bytes int64  `json:"bytes,omitempty"`
}

// Diagnose reads one saved checkpoint. It neither reads source or output
// content nor attempts to infer whether a process is currently alive.
func Diagnose(ctx context.Context, work, id, want string) (JobDiagnosis, error) {
	var out JobDiagnosis
	if e := ctx.Err(); e != nil {
		return out, e
	}
	if want != "" && !job.ValidID(want) {
		return out, ErrIdentity
	}
	var seal string
	st, e := engine.ReadSnapshot(work, id, &seal)
	if e != nil {
		return out, e
	}
	if want != "" && seal != want || !policy.BoundPlan(st.Plan, Grant{PlanID: id}) {
		return out, ErrIdentity
	}
	state, e := summarize(ctx, st, seal)
	if e != nil {
		return out, e
	}
	return describeJob(ctx, st, state.stats)
}

func jobMode(q Request) string {
	switch {
	case q.ListOnly:
		return "listing"
	case q.ReportOnly:
		return "estimate"
	case q.ProbeBackups || len(q.ProbeBlockSizes) != 0 || q.InspectDirectories || q.InodeInspection() || q.InspectMD || q.InspectLVM || q.InspectAllocation.Valid() || q.LayoutOnly || q.FindVolumes:
		return "inspection"
	default:
		return "delivery"
	}
}

func (d *JobDiagnosis) add(code string, count int, n int64) {
	if count > 0 || n > 0 {
		d.Signals = append(d.Signals, DiagnosticSignal{Code: code, Count: count, Bytes: n})
	}
}

func describeJob(ctx context.Context, st *job.State, t JobStats) (JobDiagnosis, error) {
	var empty JobDiagnosis
	r, q := &st.Report, st.Plan.Request
	s := &r.Summary
	switch st.Phase {
	case "scan", "validate", "filesystem", "streams", "export", "done":
	default:
		return empty, ErrCorrupt
	}
	d := JobDiagnosis{
		JobID: t.JobID, Snapshot: t.Snapshot, Status: t.Status, Mode: jobMode(q), Phase: st.Phase, Finished: t.Finished,
		StopPhase: t.StopPhase, StopCode: t.StopCode, Publishing: t.Publishing, ReadBytes: t.ReadBytes, Candidates: t.Candidates, Whole: t.Whole, OutputFiles: t.Files + t.RawFiles + t.TrimFiles, Written: t.Written,
		Headers: st.Markers.Headers(), Unscanned: t.Unscanned, Signals: []DiagnosticSignal{},
	}
	if t.Finished && d.Mode == "delivery" && !st.ValidReceiptOrder() {
		return empty, ErrCorrupt
	}
	if st.Pending != nil {
		d.PendingFiles++
	}
	if st.Staging != nil {
		d.PendingFiles++
	}
	if st.Batch != nil {
		d.PendingFiles += len(st.Batch.Items)
	}
	d.Unchecked = d.Headers - st.Checked
	if d.Unchecked < 0 || d.Finished && d.Unchecked > 0 {
		return empty, ErrCorrupt
	}
	if u := t.PreviewUsage; u != nil {
		n := u.Limit - u.Used
		d.PreviewRemaining = &n

	}
	if s.ScanProgress != nil && s.ScanProgress.TimedOut && d.StopCode == "" {
		d.StopCode = "scan_time"
		d.StopPhase = s.ScanProgress.Phase
	}
	d.add("source_gaps", t.Gaps, t.GapBytes)
	if r.Layout != nil && r.Layout.Status != "consistent" {
		d.add("layout_review", 1, 0)
	}
	var lost, damaged, missingSlots int
	for _, a := range r.Attachments {
		if a.Missing {
			lost++
		} else if len(a.Gaps) > 0 {
			damaged++
		}
	}
	for _, a := range r.Assemblies {
		for _, v := range a.Inventory.Arrays {
			if v.Array != a.Array {
				continue
			}
			for _, member := range v.Members {
				if member == "" {
					missingSlots++
				}
			}
		}
	}
	d.add("missing_attachments", lost, 0)
	d.add("damaged_attachments", damaged, 0)
	d.add("missing_md_slots", missingSlots, 0)
	if cov := r.Coverage; cov != nil {
		if cov.Missing < 0 || cov.Rebuilt < 0 || cov.Inferred < 0 || cov.Conflict < 0 || cov.Fallback < 0 || cov.Corrected < 0 {
			return empty, ErrCorrupt
		}
		d.add("view_missing", 0, cov.Missing)
		d.add("view_conflict", 0, cov.Conflict)
		d.add("view_inferred", 0, cov.Inferred)
		d.add("view_rebuilt", 0, cov.Rebuilt)
		d.add("view_fallback", 0, cov.Fallback)
		d.add("view_corrected", 0, cov.Corrected)
	}
	var unsupported, partial, notMatched, issues, filtered int
	for _, p := range r.Filesystems {
		switch p.Status {
		case "unsupported":
			unsupported++
		case "partial":
			partial++
		case "not_matched":
			notMatched++
		}
		issues += len(p.Issues)
		filtered += p.Filtered
	}
	d.add("unsupported_filesystems", unsupported, 0)
	d.add("partial_filesystems", partial, 0)
	d.add("unmatched_probes", notMatched, 0)
	d.add("filesystem_issues", issues, 0)
	d.add("filtered_objects", filtered, 0)
	if f := s.CarveSelection; f != nil {
		d.add("outside_start", f.Outside, 0)
		d.add("size_excluded", f.SizeExcluded, 0)
		d.add("grade_excluded", f.GradeExcluded, 0)
		d.add("score_excluded", f.ScoreExcluded, 0)
		d.add("unrated_excluded", f.UnratedExcluded, 0)
	}
	d.add("selection_unmatched", t.Unmatched, 0)
	d.add("ambiguous_objects", t.Ambiguous, 0)
	d.add("unmatched_digests", t.MissingDigests, 0)
	d.add("format_conflicts", t.Conflicts, 0)
	d.add("withheld", t.Withheld, 0)
	d.add("nested_report_only", t.Suppressed, s.SuppressedBytes)
	d.add("coalesced", t.Coalesced, s.AvoidedBytes)
	partialItems, prefix, assumptions, uncertain := 0, 0, 0, 0
	for i := range r.Candidates {
		if e := ctx.Err(); e != nil {
			return empty, e
		}
		a := &r.Candidates[i]
		if d.Finished && d.PreviewRemaining != nil && *d.PreviewRemaining > 0 && s.Preview != nil && s.Preview.Written-s.Preview.RawWritten-s.Preview.TrimWritten > 0 && a.Readable > 0 &&
			(a.Disposition == "complete" || a.Disposition == "mapped" || a.Disposition == "fragments") && !a.SelectionExcluded && !a.NestedReportOnly && (a.Correlation == nil || a.Correlation.DeliverVia == "" || a.Correlation.DeliverVia == a.ID) {
			d.SampleEligible = true
		}
		review := a.Disposition == "withheld"
		if a.Grade == "partial" {
			partialItems++
			review = true
		}
		if a.PrefixLimit != nil {
			prefix++
			review = true
		}
		if a.Grade == "hypothesis" {
			assumptions++
			review = true
		}
		if a.CarveSpace != nil && (a.CarveSpace.State == "unknown" || a.CarveSpace.State == "conflict") {
			uncertain++
			review = true
		}
		if review && len(d.Examples) < 3 {
			d.Examples = append(d.Examples, a.ID)
		}
	}
	d.add("partial_candidates", partialItems, 0)
	d.add("prefix_limited", prefix, 0)
	d.add("allocation_uncertain", uncertain, 0)
	d.add("conditional_candidates", assumptions, 0)
	d.add("delivered_hypotheses", t.Hypotheses, t.AssumedZero)
	if a := r.RawFragments; a != nil {
		d.add("raw_missing", 0, a.MissingBytes)
	}
	if a := s.CopyLimit; a != nil {
		d.add("copy_omitted", 0, a.OmittedBytes)
	}
	d.add("raw_outputs", t.RawFiles, t.RawWritten)
	d.add("trimmed_outputs", t.TrimFiles, t.TrimWritten)
	if t.Finished && d.Mode == "delivery" && d.OutputFiles == 0 {
		d.add("no_receipts", 1, 0)
	}
	d.Next = d.suggestion()
	return d, nil
}

func (d JobDiagnosis) suggestion() string {
	if !d.Finished {
		switch d.StopCode {
		case "scan_time":
			return "resume_with_original_plan"
		case "read_bytes", "write_bytes", "markers", "candidates", "stream_records":
			return "review_limit_and_replan"
		case "checkpoint_size", "listing_size", "other_limit":
			return "review_resource_limits"
		case "storage_full":
			return "check_storage_space"
		case "storage_quota":
			return "check_storage_quota"
		case "file_size_limit":
			return "check_file_size_limit"
		case "identity_mismatch":
			return "check_original_inputs"
		case "output_conflict", "unsafe_object":
			return "check_workspace_and_outputs"
		case "inconsistent", "invalid_grant", "invalid_range":
			return "check_plan_and_evidence"
		case "cancelled", "deadline":
			return "review_before_resume"
		}
		switch d.Status {
		case "blocked", "budget_exhausted", "interrupted":
			return "check_last_run"
		default:
			return "check_runner"
		}
	}
	switch d.Mode {
	case "listing":
		return "review_inventory"
	case "inspection":
		return "review_layout_or_metadata"
	case "estimate":
		if d.SampleEligible {
			return "review_sample_scope"
		}
		return "review_estimate"
	}
	if d.OutputFiles == 0 {
		return "review_scope_and_filters"
	}
	if d.Status == "partial" || len(d.Examples) != 0 {
		return "review_evidence_then_verify"
	}
	return "verify_outputs"
}
