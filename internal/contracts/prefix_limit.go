package contracts

import "math"

// PrefixLimit preserves the proposed length in Candidate.Region. Bytes is
// the exclusive logical end for output; gaps inside the prefix still count.
type PrefixLimit struct {
	Bytes         int64  `json:"bytes"`
	Eligible      int64  `json:"eligible"`
	OriginalGrade string `json:"original_grade"`
}

func (f *CarveFilter) ValidBlockLimits() bool {
	if f == nil {
		return true
	}
	for _, n := range []int64{f.MaxFileBlocks, f.MaxStreamBlocks, f.MaxFooterSearchBlocks} {
		if n < 0 || n > 0 && (f.BlockSize <= 0 || n > math.MaxInt64/f.BlockSize) {
			return false
		}
	}
	return true
}

// PrefixFor returns zero for an unchanged candidate or a limit that does
// not shorten it. Invalid block counts are rejected during planning.
func (f *CarveFilter) PrefixFor(length int64) int64 {
	if f == nil || f.MaxFileBlocks == 0 || !f.ValidBlockLimits() {
		return 0
	}
	cap := f.MaxFileBlocks * f.BlockSize
	if length <= cap {
		return 0
	}
	return cap
}

func (f *CarveFilter) ValidPrefix(x *Candidate) bool {
	if !f.ValidBlockLimits() {
		return false
	}
	n := f.PrefixFor(x.Region.Length)
	p := x.PrefixLimit
	if n == 0 {
		return p == nil
	}
	if p == nil || p.Bytes != n || p.Eligible < 0 || p.Eligible > n || p.Eligible > x.Readable || x.File != nil || x.CheckedSHA256 != "" {
		return false
	}
	switch p.OriginalGrade {
	case "verified", "structured", "partial":
		return x.Grade == "partial" && (x.Disposition == "fragments" && p.Eligible > 0 || x.Disposition == "withheld")
	case "ambiguous", "invalid", "unverified":
		return x.Grade == p.OriginalGrade && x.Disposition == "withheld"
	default:
		return false
	}
}
