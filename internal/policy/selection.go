package policy

import (
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"unicode"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// The normalized request carries exactly one ordinary object selector
// and one digest. This keeps the same pre-publication and resume checks.
// Planning a saved request must yield the identical request.
func normalizeTarget(q *c.Request, carvers int, filesystems []driver.Filesystem) error {
	if q.ExpectedFile == nil {
		return nil
	}
	t := *q.ExpectedFile
	if carvers != 0 || len(filesystems) != 1 || len(q.Methods) > 1 || len(q.CandidateIDs) != 0 ||
		q.ListOnly || q.SaveIndex || q.FromIndex != "" || q.Directory != "" || q.AllowPartial || q.IncludeLive ||
		q.PriorBlockSize != 0 || q.PriorChain != nil || q.ProbeBackups || len(q.ProbeBlockSizes) != 0 ||
		q.InspectAllocation.Valid() || q.FindVolumes || q.LayoutOnly || q.InspectMD || q.InspectLVM ||
		len(q.StreamFormats) > 0 || q.OuterOnly {
		return fmt.Errorf("%w: expected file requires one recovery method and no other selection", c.ErrGrant)
	}
	if t.Size <= 0 || t.Size > 1<<50 || t.Object == "" || strings.TrimSpace(t.Object) != t.Object || strings.IndexFunc(t.Object, unicode.IsControl) >= 0 || t.Generation == "" || !f.ValidText(t.Generation, 1024) ||
		strings.TrimSpace(t.Generation) != t.Generation || strings.IndexFunc(t.Generation, unicode.IsControl) >= 0 ||
		len(t.SHA256) != 64 {
		return c.ErrRange
	}
	if _, e := hex.DecodeString(t.SHA256); e != nil {
		return c.ErrRange
	}
	t.SHA256 = strings.ToLower(t.SHA256)
	if len(q.ObjectIDs) != 0 && !slices.Equal(q.ObjectIDs, []string{t.Object}) ||
		len(q.MatchSHA256) != 0 && !slices.Equal(q.MatchSHA256, []string{t.SHA256}) {
		return c.ErrGrant
	}
	q.ObjectIDs = []string{t.Object}
	q.MatchSHA256 = []string{t.SHA256}
	q.ExpectedFile = &t
	return nil
}

// Bind all selectors to the plan before reading a byte. Never interpret
// filesystem IDs as paths, glob patterns or arbitrary-precision numbers.
func normalizeSelection(q *c.Request, carvers int, filesystems []driver.Filesystem) error {
	if len(q.MatchSHA256) > 0 {
		if q.ListOnly || q.InspectAllocation.Valid() || q.InspectMD || q.InspectLVM || q.LayoutOnly || q.FindVolumes {
			return fmt.Errorf("%w: whole-file digests require content recovery", c.ErrGrant)
		}
		if len(q.MatchSHA256) > 4096 {
			return c.ErrBudget
		}
		values := slices.Clone(q.MatchSHA256)
		for i, v := range values {
			if len(v) != 64 {
				return c.ErrRange
			}
			if _, e := hex.DecodeString(v); e != nil {
				return c.ErrRange
			}
			values[i] = strings.ToLower(v)
		}
		slices.Sort(values)
		q.MatchSHA256 = slices.Compact(values)
	}
	if q.SaveIndex && (q.Selecting() || q.Directory != "") {
		return fmt.Errorf("%w: an index covers the unfiltered enumeration", c.ErrGrant)
	}
	if q.FromIndex != "" {
		if q.ListOnly || q.SaveIndex {
			return fmt.Errorf("%w: cannot build or list from another index", c.ErrGrant)
		}
		id, seal, ok := strings.Cut(q.FromIndex, ".")
		if !ok || len(id) != 64 || len(seal) != 64 || q.FromIndex != strings.ToLower(q.FromIndex) {
			return c.ErrRange
		}
		if _, e := hex.DecodeString(id + seal); e != nil {
			return c.ErrRange
		}
	}
	if !q.ListOnly && !q.SaveIndex && !q.Selecting() && q.FromIndex == "" {
		return nil
	}
	// With any carver, reuse only marker positions. A mixed scan
	// must enumerate the filesystem and reapply directory, allocation
	// and content checks. It is not a metadata-only listing.
	if carvers > 0 && !q.ListOnly && !q.Selecting() && (q.Directory == "" || len(filesystems) > 0) &&
		q.RawBlockSize == 0 && !q.LayoutOnly && !q.FindVolumes && !q.InspectMD && !q.InspectLVM && !q.InspectAllocation.Valid() &&
		!q.InspectDirectories && !q.InodeInspection() && !q.ProbeBackups && len(q.ProbeBlockSizes) == 0 {
		return nil
	}
	if carvers != 0 || len(filesystems) == 0 || q.LayoutOnly || q.InspectMD || q.InspectLVM || q.InspectAllocation.Valid() || q.FindVolumes || q.OuterOnly {
		return fmt.Errorf("%w: listing and object selection require filesystem drivers only", c.ErrGrant)
	}
	if !q.Selecting() {
		return nil
	}
	if len(filesystems) != 1 || len(q.ObjectIDs) > 0 && len(q.CandidateIDs) > 0 {
		return fmt.Errorf("%w: choose one filesystem and one kind of selector", c.ErrGrant)
	}
	if len(q.ObjectIDs)+len(q.CandidateIDs) > 4096 {
		return c.ErrBudget
	}
	total := 0
	normalize := func(values []string, exact bool) ([]string, error) {
		values = slices.Clone(values)
		slices.Sort(values)
		for i, id := range values {
			total += len(id)
			if total > 256<<10 {
				return nil, c.ErrBudget
			}
			if id == "" || !f.ValidText(id, 1024) || i > 0 && id == values[i-1] {
				return nil, c.ErrRange
			}
			if exact {
				suffix, ok := strings.CutPrefix(id, filesystems[0].Spec.Name+"-")
				if !ok || len(suffix) != 64 || suffix != strings.ToLower(suffix) {
					return nil, c.ErrRange
				}
				if _, e := hex.DecodeString(suffix); e != nil {
					return nil, c.ErrRange
				}
			}
		}
		return values, nil
	}
	var e error
	q.ObjectIDs, e = normalize(q.ObjectIDs, false)
	if e != nil {
		return e
	}
	q.CandidateIDs, e = normalize(q.CandidateIDs, true)
	return e
}
