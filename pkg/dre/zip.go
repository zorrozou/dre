package dre

import (
	"context"
	"github.com/zorrozou/dre/internal/audit"
	"github.com/zorrozou/dre/pkg/filecheck"
)

type ZIPOptions = audit.ZIPOptions
type ZIPResult = audit.ZIPResult

// MaxZIPEntryBytes limits each of the input and expanded in-memory objects.
const MaxZIPEntryBytes = filecheck.MaxZIPEntryBytes

// ZIPContent checks and decodes one already delivered zip-entry by its
// candidate ID. The source can be offline. No path from the ZIP is trusted.
// The caller must supply the original approval, current snapshot and positive
// record and expansion limits. Content is omitted unless IncludeData is set.
// No job, receipt, file or directory is created or changed.
func ZIPContent(ctx context.Context, p PlanSpec, g Grant, opt ZIPOptions) (ZIPResult, error) {
	return audit.ZIPContent(ctx, p, g, opt)
}
