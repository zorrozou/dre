package contracts

const CopyLimitVersion = "+copy-to-limit/1"

// CopyLimit describes the deterministic prefix of the approved output
// sequence. This plan does not prove any byte has actually been published.
type CopyLimit struct {
	Payload       PayloadLimit `json:"payload,omitzero"`
	Limit         int64        `json:"limit"`
	EligibleFiles int          `json:"eligible_files"`
	EligibleBytes int64        `json:"eligible_bytes"`
	PlannedFiles  int          `json:"planned_files"`
	PlannedBytes  int64        `json:"planned_bytes"`
	OmittedBytes  int64        `json:"omitted_bytes"`
	CutCandidate  string       `json:"cut_candidate,omitempty"`
	CutOffset     int64        `json:"cut_offset,omitempty"`
	CutFrom       int64        `json:"cut_from,omitempty"`
	CutTo         int64        `json:"cut_to,omitempty"`
}

// Permit an explicit prefix only for normal output. A reference match,
// assumed bytes, raw block map or derivative cannot be clipped safely.
func (q Request) ValidCopyScope() bool {
	return q.CopyToLimit && q.AllowPartial && q.Budget.WriteBytes >= 0 && q.Budget.PayloadBytes >= 0 && (q.Budget.WriteBytes > 0 || q.Budget.PayloadBytes > 0) && !q.InodeInspection() && !q.ListOnly && !q.Trim && q.RawBlockSize == 0 && !q.ZeroHypotheses() && q.ExpectedFile == nil && len(q.MatchSHA256) == 0 &&
		!q.InspectMD && !q.InspectLVM && !q.LayoutOnly && !q.FindVolumes && !q.InspectDirectories && !q.InspectAllocation.Valid() && !q.ProbeBackups && len(q.ProbeBlockSizes) == 0
}
