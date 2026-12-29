package catalog

import (
	"cmp"
	"context"
	"slices"

	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// MaxDeletedRanges bounds comparison of a single NTFS selection or report.
// Exhaustion is an explicit lack of comparison, never a partial conclusion.
const MaxDeletedRanges = 1 << 18
const maxDeletedSpaces = 4096

type deletedSpace struct {
	view, storage, volume, tree, snapshot, member string
}
type deletedRange struct {
	space, row int
	start, end int64
}

// DeletedReview counts selected rows once, regardless of the number of
// intersecting ranges. Absence of overlap does not prove ownership.
type DeletedReview struct {
	Count      int
	Incomplete bool
	shared     []bool
}

func (a *DeletedReview) mark(i, n int) {
	if a.shared == nil {
		a.shared = make([]bool, n)
	}
	if !a.shared[i] {
		a.shared[i] = true
		a.Count++
	}
}

func (a DeletedReview) Overlaps(i int) bool { return i >= 0 && i < len(a.shared) && a.shared[i] }

// BeforeSelection supplies only a warning for a selected deleted object.
// A comparison cannot include unobserved or unreadable allocations.
func (a DeletedReview) BeforeSelection(i int, x c.Candidate) string {
	if x.Driver != "ntfs" || x.File == nil || x.File.Status != f.Deleted {
		return ""
	}
	if a.Incomplete {
		return c.NTFSMappingIncomplete
	}
	if a.Overlaps(i) {
		return c.NTFSMappingShared
	}
	return ""
}

// ReviewDeleted compares one metadata set at a time. Only NTFS deleted file mappings participate.
// In particular, hard links do not add extra ranges and a live reflink on
// another filesystem does not become a warning about a deleted file.
func ReviewDeleted(ctx context.Context, rows []c.Candidate, limit int) (DeletedReview, error) {
	var result DeletedReview
	incomplete := DeletedReview{Incomplete: true}
	var ranges []deletedRange
	spaces := make(map[deletedSpace]int)
	for i := range rows {
		if i%256 == 0 {
			if e := ctx.Err(); e != nil {
				return DeletedReview{}, e
			}
		}
		x := &rows[i]
		o := x.File
		if x.Driver != "ntfs" || o == nil || o.Status != f.Deleted {
			continue
		}
		before := len(ranges)
		k := o.Key
		if x.ViewID == "" || k.Volume == "" || k.Object == "" || k.Generation == "" || k.StorageVersion != x.StorageVersion {
			return incomplete, nil
		}
		add := func(member string, off, length int64) bool {
			s := c.Span{Offset: off, Length: length}
			if len(ranges) >= limit || member == "" || !s.Valid() {
				return false
			}
			loc := deletedSpace{x.ViewID, k.StorageVersion, k.Volume, k.Tree, k.Snapshot, member}
			id, ok := spaces[loc]
			if !ok {
				if len(spaces) >= maxDeletedSpaces {
					return false
				}
				id = len(spaces)
				spaces[loc] = id
			}
			ranges = append(ranges, deletedRange{id, i, off, s.End()})
			return true
		}
		for j := range o.Runs {
			if j%256 == 0 {
				if e := ctx.Err(); e != nil {
					return DeletedReview{}, e
				}
			}
			r := &o.Runs[j]
			switch r.State {
			case f.Data:
				if r.Unit != nil || !add(r.Member, r.Physical, r.Length) {
					return incomplete, nil
				}
			case f.Decoded:
				// Compare the storage inputs, never a decompressed output length.
				if r.Unit == nil || r.Unit.Codec != "lznt1" || len(r.Unit.Inputs) == 0 {
					return incomplete, nil
				}
				for _, input := range r.Unit.Inputs {
					if !add(input.Member, input.Physical, input.Length) {
						return incomplete, nil
					}
				}
			case f.Zero, f.Missing, f.Unreadable, f.AssumedZero:
			// A missing or sparse logical interval does not claim stored bytes.
			default:
				return incomplete, nil
			}
		}
		// A filtered report omits the other claimant. Carry forward the
		// observation without copying any metadata about the other file.
		switch x.NTFSMappingBeforeSelection {
		case "":
		case c.NTFSMappingShared:
			if before == len(ranges) {
				return incomplete, nil
			}
			result.mark(i, len(rows))
		default:
			return incomplete, nil
		}
	}
	if e := ctx.Err(); e != nil {
		return DeletedReview{}, e
	}
	slices.SortFunc(ranges, func(a, b deletedRange) int {
		if n := cmp.Compare(a.space, b.space); n != 0 {
			return n
		}
		return cmp.Compare(a.start, b.start)
	})
	// In a connected component with two or more distinct keys, each key
	// touches another key somewhere. This linear sweep also handles nested
	// ranges and avoids forming every pair of identical claims.
	for i := 0; i < len(ranges); {
		if e := ctx.Err(); e != nil {
			return DeletedReview{}, e
		}
		base := ranges[i]
		end, j := base.end, i+1
		distinct := false
		for j < len(ranges) && ranges[j].space == base.space && ranges[j].start < end {
			next := ranges[j]
			if !distinct && rows[base.row].File.Key != rows[next.row].File.Key {
				distinct = true
			}
			end = max(end, next.end)
			j++
		}
		if distinct {
			for _, r := range ranges[i:j] {
				result.mark(r.row, len(rows))
			}
		}
		i = j
	}
	return result, ctx.Err()
}
