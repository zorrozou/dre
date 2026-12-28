package dre

import (
	"cmp"
	"context"
	"slices"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// These limits bound temporary storage independently of the size of a
// caller-supplied Report. Exhaustion is an explicit lack of comparison.
const maxDeletedRanges = 1 << 18
const maxDeletedSpaces = 4096

// NTFSOverlapStats counts candidates, not unique files, pairs or bytes.
// Absence of observed overlap is never a statement of historical ownership.
type NTFSOverlapStats struct {
	NTFSOverlap           int  `json:"ntfs_overlap_candidates,omitempty"`
	NTFSOverlapIncomplete bool `json:"ntfs_overlap_incomplete,omitempty"`
}

type deletedSpace struct {
	view, storage, volume, tree, snapshot, member string
}
type deletedRange struct {
	space, row int
	start, end int64
}
type deletedReview struct {
	NTFSOverlapStats
	shared []bool
}

func (a deletedReview) overlaps(i int) bool {
	return i >= 0 && i < len(a.shared) && a.shared[i]
}

// Review one saved job at a time. Only NTFS deleted file mappings participate.
// In particular, hard links do not add extra ranges and a live reflink on
// another filesystem does not become a warning about a deleted file.
func reviewDeleted(ctx context.Context, rows []Candidate, limit int) (deletedReview, error) {
	var result deletedReview
	incomplete := deletedReview{NTFSOverlapStats: NTFSOverlapStats{NTFSOverlapIncomplete: true}}
	var ranges []deletedRange
	spaces := make(map[deletedSpace]int)
	for i := range rows {
		if i%256 == 0 {
			if e := ctx.Err(); e != nil {
				return deletedReview{}, e
			}
		}
		x := &rows[i]
		o := x.File
		if x.Driver != "ntfs" || o == nil || o.Status != f.Deleted {
			continue
		}
		k := o.Key
		if x.ViewID == "" || k.Volume == "" || k.Object == "" || k.Generation == "" || k.StorageVersion != x.StorageVersion {
			return incomplete, nil
		}
		add := func(member string, off, length int64) bool {
			s := Span{Offset: off, Length: length}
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
					return deletedReview{}, e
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
	}
	if e := ctx.Err(); e != nil {
		return deletedReview{}, e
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
			return deletedReview{}, e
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
			if result.shared == nil {
				result.shared = make([]bool, len(rows))
			}
			for _, r := range ranges[i:j] {
				if !result.shared[r.row] {
					result.shared[r.row] = true
					result.NTFSOverlap++
				}
			}
		}
		i = j
	}
	return result, ctx.Err()
}
