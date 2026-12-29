package dre

import (
	"context"

	"github.com/zorrozou/dre/internal/catalog"
)

const maxDeletedRanges = catalog.MaxDeletedRanges

// NTFSOverlapStats counts candidates, not unique files, pairs or bytes.
// Absence of observed overlap is never a statement of historical ownership.
type NTFSOverlapStats struct {
	NTFSOverlap           int  `json:"ntfs_overlap_candidates,omitempty"`
	NTFSOverlapIncomplete bool `json:"ntfs_overlap_incomplete,omitempty"`
}

type deletedReview struct {
	NTFSOverlapStats
	comparison catalog.DeletedReview
}

func (a deletedReview) overlaps(i int) bool { return a.comparison.Overlaps(i) }

func reviewDeleted(ctx context.Context, rows []Candidate, limit int) (deletedReview, error) {
	a, err := catalog.ReviewDeleted(ctx, rows, limit)
	if err != nil {
		return deletedReview{}, err
	}
	return deletedReview{NTFSOverlapStats: NTFSOverlapStats{NTFSOverlap: a.Count, NTFSOverlapIncomplete: a.Incomplete}, comparison: a}, nil
}
