package dre

import (
	"context"

	"github.com/zorrozou/dre/internal/audit"
	"github.com/zorrozou/dre/pkg/filecheck"
)

type WorkbookBatchOptions = audit.WorkbookBatchOptions
type WorkbookBatchResult = audit.WorkbookBatchResult
type WorkbookGroup = audit.WorkbookGroup
type WorkbookLocations = audit.WorkbookLocations

const MaxWorkbookBatch = audit.MaxWorkbookBatch

// FindWorkbooks checks up to MaxWorkbookBatch distinct delivered IDs in
// a single completed job. Identical copies are verified separately and
// searched together. A failed receipt check invalidates the entire batch.
func FindWorkbooks(ctx context.Context, p PlanSpec, g Grant, opt WorkbookBatchOptions) (WorkbookBatchResult, error) {
	return audit.FindWorkbooks(ctx, p, g, opt)
}

type WorkbookOptions = audit.WorkbookOptions
type WorkbookResult = audit.WorkbookResult
type WorkbookQuery = filecheck.WorkbookQuery
type WorkbookHit = filecheck.WorkbookHit
type WorkbookReport = filecheck.WorkbookReport

const (
	MaxWorkbookBytes = filecheck.MaxWorkbookBytes
	MaxWorkbookText  = filecheck.MaxWorkbookText
	MaxWorkbookHits  = filecheck.MaxWorkbookHits
)

var ErrWorkbook = filecheck.ErrWorkbook

// FindWorkbook looks for stored text in an authorized, complete XLSX or
// BIFF8 delivery. It checks the receipt on every call. This read-only
// operation needs the output file and current job, not the source disk.
// The returned coordinates include neither cell values nor sheet names.
func FindWorkbook(ctx context.Context, p PlanSpec, g Grant, opt WorkbookOptions) (WorkbookResult, error) {
	return audit.FindWorkbook(ctx, p, g, opt)
}
