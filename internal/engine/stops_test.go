package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/job"
)

func TestRecordedLimit(t *testing.T) {
	for _, tt := range []struct {
		err          error
		denied       bool
		status, code string
	}{
		{c.ErrBudget, false, "budget_exhausted", "other_limit"},
		{c.ErrBudget, true, "budget_exhausted", "read_bytes"},
		{c.ErrScanTime, true, "budget_exhausted", "scan_time"},
		{limitWrite, true, "budget_exhausted", "write_bytes"},
		{limitMatches, true, "budget_exhausted", "candidates"},
		{limitStreams, true, "budget_exhausted", "stream_records"},
		{job.ErrCheckpointSize, true, "budget_exhausted", "checkpoint_size"},
		{limitState, true, "budget_exhausted", "listing_size"},
		{context.Canceled, true, "interrupted", "cancelled"},
		{context.DeadlineExceeded, false, "interrupted", "deadline"},
		{c.ErrConflict, false, "blocked", "output_conflict"},
		{c.ErrIdentity, false, "blocked", "identity_mismatch"},
		{c.ErrUnsafe, false, "blocked", "unsafe_object"},
		{c.ErrRange, false, "interrupted", "invalid_range"},
		{c.ErrGrant, false, "interrupted", "invalid_grant"},
		{c.ErrCorrupt, false, "interrupted", "inconsistent"},
		{errors.New("some other cause"), true, "interrupted", "other"},
	} {
		fmtErr := fmt.Errorf("an untrusted label here: %w", tt.err)
		status, code := stopReason(fmtErr, tt.denied)
		if status != tt.status || code != tt.code || strings.Contains(code, "label") {
			t.Fatal(tt, status, code)
		}
		if (status == "budget_exhausted") != errors.Is(fmtErr, c.ErrBudget) {
			t.Fatal("broken budget contract")
		}
	}
}
