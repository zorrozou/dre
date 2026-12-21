package dre

import (
	"context"

	"github.com/zorrozou/dre/internal/compare"
	"github.com/zorrozou/dre/internal/engine"
)

type (
	CompareQuery     = compare.Options
	Comparison       = compare.Page
	ComparisonCounts = compare.Counts
	ComparisonRow    = compare.Row
	DeliveryTotals   = compare.Totals
	DeliveryState    = compare.Delivery
	CoverageChange   = compare.Bytes
	AddedMember      = compare.Addition
)

// QueryComparison compares two finished jobs in a trusted work directory.
// It reads their committed reports only. The first job is the baseline.
// Byte counts refer to candidate-relative receipt ranges, not distinct disk
// sectors. It never reopens either image, merges data or authorizes export.
func QueryComparison(ctx context.Context, work, before, after string, q CompareQuery) (Comparison, error) {
	if err := ctx.Err(); err != nil {
		return Comparison{}, err
	}
	a, err := engine.ReadCheckpoint(work, before)
	if err != nil {
		return Comparison{}, err
	}
	if err = ctx.Err(); err != nil {
		return Comparison{}, err
	}
	b, err := engine.ReadCheckpoint(work, after)
	if err != nil {
		return Comparison{}, err
	}
	return compare.Build(ctx, a, b, q)
}
