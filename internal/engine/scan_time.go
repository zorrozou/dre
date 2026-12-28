package engine

import (
	"context"
	"errors"
	"time"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
)

// Each run or resume may spend at most this long in discovery and validation.
// Approval, identity checks and delivery use only the caller's context. No
// background goroutine keeps reading a source after this call returns.
func (x *run) scanWithBudget(q c.Request, drivers []driver.Driver) error {
	ctx := x.ctx
	st := x.state
	seconds := q.Budget.ScanSeconds
	if seconds == 0 || (st.Phase != "scan" && st.Phase != "validate") {
		return x.scanPass(ctx, q, drivers)
	}
	child, cancel := context.WithTimeoutCause(ctx, time.Duration(seconds)*time.Second, c.ErrScanTime)
	defer cancel()
	err := x.scanPass(child, q, drivers)
	// Keep I/O, caller cancellation and other budget errors distinct from
	// the timer even if they occur concurrently with it.
	if err != nil && !errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if context.Cause(child) == c.ErrScanTime {
		// A slow validation pass need not reach the next regular batch of 32.
		// Keep only fully resolved headers, after a fresh source identity check.
		if st.Phase == "validate" && st.Checked%32 != 0 {
			if e := x.file.Check(); e != nil {
				return e
			}
			if e := x.save("validation-stop"); e != nil {
				return e
			}
		}
		return c.ErrScanTime
	}
	return err
}
