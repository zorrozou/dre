package dre

import (
	"context"
	"github.com/zorrozou/dre/internal/audit"
)

type VerifyOptions = audit.Options
type VerifyEntry = audit.Entry
type VerifyResult = audit.Result

const MaxVerifyDetails = audit.MaxDetails

// Verify re-reads published output in a finished job. The original
// images may be offline. Inspect AllVerified and Issues in the returned
// result. Errors mean no trustworthy verification pass was completed.
func Verify(ctx context.Context, p PlanSpec, g Grant, opt VerifyOptions) (VerifyResult, error) {
	return audit.Verify(ctx, p, g, opt)
}
