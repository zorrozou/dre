package contracts

const JoinVersion = "+join-fragments/1"

// ValidJoinScope permits adjacent, already authorized partial ranges. It
// never creates missing bytes, a new object or another kind of authority.
func (q Request) ValidJoinScope() bool {
	return q.JoinFragments && q.AllowPartial && !q.ListOnly && q.RawBlockSize == 0 && !q.ZeroHypotheses() && q.ExpectedFile == nil && len(q.MatchSHA256) == 0 &&
		!q.InspectMD && !q.InspectLVM && !q.LayoutOnly && !q.FindVolumes && !q.InspectDirectories && !q.InspectAllocation.Valid() && !q.ProbeBackups && len(q.ProbeBlockSizes) == 0
}
