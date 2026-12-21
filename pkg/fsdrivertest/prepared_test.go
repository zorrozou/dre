package fsdrivertest_test

import (
	"context"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	ft "github.com/zorrozou/dre/pkg/fsdrivertest"
	"testing"
)

type prepareCase struct {
	*example
	fault string
}

func (d prepareCase) Prepare(ctx context.Context, v f.Volume) (f.Probe, f.StartScanner, error) {
	if d.fault == "ignored-cancel" && ctx.Err() != nil {
		return f.Probe{}, nil, nil
	}
	p, e := d.Probe(ctx, v)
	if e != nil {
		return f.Probe{}, nil, e
	}
	if d.fault == "mutated-probe" {
		p.Reason = "other"
	}
	start := func(ctx context.Context) (f.Scanner, error) {
		if d.fault == "ignored-open-cancel" && ctx.Err() != nil {
			return nil, nil
		}
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		if d.fault == "nil-scanner" {
			return nil, nil
		}
		s, e := d.Open(ctx, v, p)
		if d.fault != "different-batch" || e != nil {
			return s, e
		}
		return f.ScanFunc(func(ctx context.Context, at uint64, limit int) (f.Batch, error) {
			b, e := s.Next(ctx, at, limit)
			if at > 0 {
				b.Issues = []f.Finding{{Check: "not replayable", Result: "unknown", Reason: "transient"}}
			}
			return b, e
		}), nil
	}
	if d.fault == "missing-start" {
		start = nil
	}
	return p, start, nil
}
func TestPreparedConformance(t *testing.T) {
	for _, bad := range []string{"", "ignored-cancel", "mutated-probe", "ignored-open-cancel", "nil-scanner", "different-batch", "missing-start", "opened-unmatched", "opened-unsupported"} {
		t.Run("case-"+bad, func(t *testing.T) {
			d := prepareCase{example: &example{}, fault: bad}
			opts := ft.Options{Digests: want()}
			if bad == "opened-unmatched" {
				d.mode = "unmatched"
				opts = ft.Options{Expect: ft.NotMatched}
			}
			if bad == "opened-unsupported" {
				d.mode = "unsupported"
				opts = ft.Options{Expect: ft.Unsupported}
			}
			_, err := ft.Check(t.Context(), d, input(t), opts)
			if (err == nil) != (bad == "") {
				t.Fatal(bad, err)
			}
		})
	}
}
