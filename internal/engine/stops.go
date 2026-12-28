package engine

import (
	"context"
	"errors"
	"fmt"

	"github.com/zorrozou/dre/internal/carve"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/job"
)

// Retain errors.Is(ErrBudget) while recording the actual limit at
// its decision point. Do not infer causes from rounded counters.
var (
	limitWrite   = fmt.Errorf("%w: output bytes", c.ErrBudget)
	limitMatches = fmt.Errorf("%w: candidate count", c.ErrBudget)
	limitStreams = fmt.Errorf("%w: stream count", c.ErrBudget)
	limitState   = fmt.Errorf("%w: listing size", c.ErrBudget)
)

// No path, parser error text or user-provided fields in stop codes.
// An unknown cause is deliberately coarse. Old jobs have no stop code.
func stopReason(err error, readDenied bool) (string, string) {
	storage := StorageStopCode(err)
	switch {
	case errors.Is(err, c.ErrConflict):
		return "blocked", "output_conflict"
	case errors.Is(err, c.ErrUnsafe):
		return "blocked", "unsafe_object"
	case errors.Is(err, c.ErrIdentity):
		return "blocked", "identity_mismatch"
	case storage != "":
		return "interrupted", storage
	case errors.Is(err, c.ErrScanTime):
		return "budget_exhausted", "scan_time"
	case errors.Is(err, limitWrite):
		return "budget_exhausted", "write_bytes"
	case errors.Is(err, limitMatches):
		return "budget_exhausted", "candidates"
	case errors.Is(err, limitStreams):
		return "budget_exhausted", "stream_records"
	case errors.Is(err, job.ErrCheckpointSize):
		return "budget_exhausted", "checkpoint_size"
	case errors.Is(err, limitState):
		return "budget_exhausted", "listing_size"
	case carve.MarkerLimit(err):
		return "budget_exhausted", "markers"
	case errors.Is(err, c.ErrBudget) && readDenied:
		return "budget_exhausted", "read_bytes"
	case errors.Is(err, c.ErrBudget):
		return "budget_exhausted", "other_limit"
	case errors.Is(err, context.Canceled):
		return "interrupted", "cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		return "interrupted", "deadline"
	case errors.Is(err, c.ErrGrant):
		return "interrupted", "invalid_grant"
	case errors.Is(err, c.ErrRange):
		return "interrupted", "invalid_range"
	case errors.Is(err, c.ErrCorrupt):
		return "interrupted", "inconsistent"
	default:
		return "interrupted", "other"
	}
}
