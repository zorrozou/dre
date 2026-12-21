package fsdriver

import (
	"context"
	c "github.com/zorrozou/dre/internal/contracts"
)

type BlockEvidence = c.BlockEvidence
type BlockExample = c.BlockExample

// BlockOptions is per probe. All sizes share one budget. A driver must
// return an error if it cannot complete any requested entry.
type BlockOptions struct {
	Sizes         []int64
	MaxCandidates int
	MaxRecord     int64
}

// BlockProber optionally examines historical block sizes over one granted
// volume, independently of the current filesystem header. ProbeBlocks must
// never infer ownership from location, export files or select a winner.
// Return one row per requested size, sorted by size. Examples identify
// actual matching roots and are capped at eight per row.
type BlockProber interface {
	Driver
	BlockSizes() []int64
	ProbeBlocks(context.Context, Volume, BlockOptions) ([]BlockEvidence, error)
}
