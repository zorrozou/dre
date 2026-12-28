package dre

import (
	"context"
	"github.com/zorrozou/dre/internal/selfcheck"
)

type SelfTestReport = selfcheck.Report
type SelfTestCheck = selfcheck.Check

// SelfTest exercises the built-in registry with synthetic memory views.
// It never selects a source or work directory or invokes an external
// filesystem driver. A non-nil error invalidates the partial report.
func SelfTest(ctx context.Context) (SelfTestReport, error) {
	if e := ctx.Err(); e != nil {
		return SelfTestReport{}, e
	}
	engine, e := New()
	if e != nil {
		return SelfTestReport{}, e
	}
	if _, e = engine.Describe(); e != nil {
		return SelfTestReport{}, e
	}
	return selfcheck.Run(ctx, engine.registry)
}
