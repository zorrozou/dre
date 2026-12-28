package dre

import (
	"context"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/engine"
)

type PreviewUsage = c.PreviewUsage
type SampleRange = c.SampleRange
type Sample = c.Sample
type SampleResponse = c.SampleResponse

const (
	MaxPreviewBudget = c.MaxPreviewBudget
	MaxSampleBytes   = c.MaxSampleBytes
	MaxSampleRanges  = c.MaxSampleRanges
)

// ReadSamples reopens an explicitly authorized, completed report on the
// exact snapshot from QueryStats. A successful call changes that snapshot.
// No response bytes are present in subsequent queries.
func ReadSamples(ctx context.Context, p PlanSpec, g Grant, snapshot string, items []SampleRange) (SampleResponse, error) {
	return defaultEngine().ReadSamples(ctx, p, g, snapshot, items)
}

func (e *Engine) ReadSamples(ctx context.Context, p PlanSpec, g Grant, snapshot string, items []SampleRange) (SampleResponse, error) {
	return engine.ReadSamples(e.registry, ctx, p, g, snapshot, items)
}
