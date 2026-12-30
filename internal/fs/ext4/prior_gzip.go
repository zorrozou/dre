package ext4

import (
	"context"

	"github.com/zorrozou/dre/internal/content"
	gz "github.com/zorrozou/dre/internal/validate/gzip"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Recover the original compressed bytes of the first verified member.
// The name, comment and any following members confer no authority.
func (s *rawSearch) gzipPrefix(ctx context.Context, m rawMapping, view content.View, runs []f.Run, end int64) (bool, error) {
	if end < 10 {
		return false, nil
	}
	matches, e := gz.CheckWithBudget(ctx, view, 0, end, s.options.MaxExpanded, &s.archiveBudget.Expanded)
	if e != nil {
		return false, e
	}
	if len(matches) == 0 {
		return false, nil
	}
	if len(matches) != 1 {
		return false, f.ErrCorrupt
	}
	hit := matches[0]
	switch hit.Result {
	case "unbounded":
		if hit.Reason == gz.GapBeforeEnd || end < runs[len(runs)-1].End() {
			s.unavailable++
		} else if hit.Reason == gz.ExpansionLimit || end == s.options.MaxRecord {
			s.limited++
		} else if e = s.rememberShort(runs); e != nil {
			return false, e
		}
		return false, nil
	case "failed":
		s.badArchive++
		return false, nil
	case "passed":
	default:
		return false, f.ErrCorrupt
	}
	if hit.Codec != "gzip" || hit.End < 20 || hit.End > end {
		return false, f.ErrCorrupt
	}
	return true, s.acceptArchive(m, hit, false, false)
}
