package contracts

// ReferenceScore is an opt-in match to the fixture for a named historical
// signature rule. Points are independent of the candidate's evidence grade.
type ReferenceScore struct {
	Rule   string `json:"rule"`
	Points int    `json:"points"`
}

func gradeRank(grade string) int {
	switch grade {
	case "verified":
		return 3
	case "structured":
		return 2
	case "partial":
		return 1
	}
	return 0
}

func (f CarveFilter) GradeAllowed(grade string) bool {
	return f.MinGrade == "" || gradeRank(f.MinGrade) > 0 && gradeRank(grade) >= gradeRank(f.MinGrade)
}

func (f CarveFilter) ValidThresholds() bool {
	return (f.MinGrade == "" || gradeRank(f.MinGrade) > 0) && (f.MinConfidence == nil || *f.MinConfidence >= 0 && *f.MinConfidence <= 100)
}

// Charge each rejected candidate exactly once. An invalid record cannot
// manufacture room for additional candidates by wrapping the sum.
func (a CarveSelection) Remaining(n int) int {
	for _, count := range []int{a.Outside, a.SizeExcluded, a.GradeExcluded, a.ScoreExcluded, a.UnratedExcluded} {
		if count < 0 || count > n {
			return -1
		}
		n -= count
	}
	return n
}

func (a CarveSelection) ValidExclusions(f CarveFilter) bool {
	return (f.MinGrade != "" || a.GradeExcluded == 0) &&
		(f.MinConfidence != nil && *f.MinConfidence > 0 || a.ScoreExcluded == 0 && a.UnratedExcluded == 0)
}
