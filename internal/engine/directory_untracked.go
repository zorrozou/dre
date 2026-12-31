package engine

import (
	"sort"

	c "github.com/zorrozou/dre/internal/contracts"
)

// A hypothetical record is weaker evidence than an indexed free slot.
// Its address cannot identify a live page or an indexed target. Validate
// repeated links without expanding a region for every duplicate.
func validUntrackedSlots(r *c.DirectoryReport, w c.Span, recordSize int64, regions []c.Span, owners map[string]bool, allow bool) bool {
	var missing map[string]int64
	var objects map[int64]string
	for _, e := range r.Entries {
		s := e.Slot
		if e.Target != "untracked" {
			if s != nil && s.UntrackedRecord != nil {
				return false
			}
			continue
		}
		if !allow || s == nil || s.Unused == nil || s.UntrackedRecord == nil || e.Evidence != "slack" || owners[e.Object] || e.Page < 0 || e.Page >= len(r.Pages) || r.Pages[e.Page].Kind != "leaf-data" {
			return false
		}
		a := *s.UntrackedRecord
		b := r.BlockSize
		if recordSize < 128 || b < recordSize || a.Length != recordSize || a.Offset < b || a.Offset%recordSize != 0 {
			return false
		}
		block := c.Span{Offset: a.Offset / b * b, Length: b}
		if !w.Contains(block) || !block.Contains(a) {
			return false
		}
		i := sort.Search(len(regions), func(i int) bool { return regions[i].End() > block.Offset })
		if i < len(regions) && regions[i].Offset < block.End() {
			return false
		}
		if missing == nil {
			missing = map[string]int64{}
			objects = map[int64]string{}
		}
		if at, ok := missing[e.Object]; ok && at != a.Offset {
			return false
		}
		if other, ok := objects[a.Offset]; ok && other != e.Object {
			return false
		}
		missing[e.Object] = a.Offset
		objects[a.Offset] = e.Object
	}
	if len(missing) != 0 {
		for _, e := range r.Entries {
			if _, ok := missing[e.Object]; ok && e.Target != "untracked" {
				return false
			}
		}
	}
	return true
}
