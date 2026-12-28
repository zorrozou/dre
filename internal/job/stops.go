package job

// Absence of a code is valid for older versions. Only public, stable
// categories can be printed. Enforce consistency with the saved status.
func (s *State) validStop() bool {
	q := s.Plan.Request
	r := &s.Report.Summary
	if r.StopSaveFailed {
		return false
	}
	if r.StopCode == "" {
		return r.StopPhase == ""
	}
	switch r.StopPhase {
	case "scan", "validate", "filesystem", "streams", "export", "done":
	default:
		return false
	}
	switch r.StopCode {
	case "output_conflict", "unsafe_object", "identity_mismatch":
		return r.Status == "blocked"
	case "scan_time":
		return r.Status == "budget_exhausted" && q.Budget.ScanSeconds > 0 && r.ScanProgress != nil && r.ScanProgress.TimedOut
	case "write_bytes":
		return r.Status == "budget_exhausted" && q.Budget.WriteBytes > 0 && !q.ReportOnly && r.Written <= q.Budget.WriteBytes
	case "read_bytes":
		return r.Status == "budget_exhausted" && q.Budget.ReadBytes > 0 && r.ReadBytes <= q.Budget.ReadBytes
	case "candidates", "markers", "stream_records":
		return r.Status == "budget_exhausted" && q.Budget.Candidates > 0
	case "checkpoint_size", "listing_size", "other_limit":
		return r.Status == "budget_exhausted"
	case "storage_full", "storage_quota", "file_size_limit", "cancelled", "deadline", "invalid_grant", "invalid_range", "inconsistent", "other":
		return r.Status == "interrupted"
	default:
		return false
	}
}
