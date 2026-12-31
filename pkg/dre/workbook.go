package dre

import (
	"context"

	"github.com/zorrozou/dre/internal/audit"
	"github.com/zorrozou/dre/pkg/filecheck"
)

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
