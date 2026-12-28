package engine_test

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/zorrozou/dre/internal/engine"
	"github.com/zorrozou/dre/internal/testkit"
	d "github.com/zorrozou/dre/pkg/dre"
)

func TestStorageInterruption(t *testing.T) {
	var data []byte
	var bodies [][]byte
	for i := 0; i < 4; i++ {
		b := testkit.Envelope(519 + i)
		data = append(data, b...)
		bodies = append(bodies, b)
	}
	stages := []string{"batch", "checked", "validated", "reserved", "writing", "intent", "published", "receipt", "batch-reserved", "batch-writing", "batch-ready"}
	for _, tt := range []struct {
		err        error
		code, next string
	}{
		{syscall.ENOSPC, "storage_full", "check_storage_space"},
		{syscall.EDQUOT, "storage_quota", "check_storage_quota"},
		{syscall.EFBIG, "file_size_limit", "check_file_size_limit"},
	} {
		for _, stage := range stages {
			t.Run(tt.code+"/"+stage, func(t *testing.T) {
				q := sample(t, data)
				q.Drivers = []string{"lucene"}
				if stage == "checked" {
					q.Budget.ScanSeconds = 120
				}
				if strings.HasPrefix(stage, "batch-") {
					q.Jobs = 4
				}
				p, g := plan(t, q)
				ctx := t.Context()
				var once atomic.Bool
				got, e := engine.Run(ctx, p, g, false, func(at string) error {
					if at == stage && once.CompareAndSwap(false, true) {
						return &os.PathError{Op: "write", Path: "private", Err: tt.err}
					}
					return nil
				})
				if !errors.Is(e, tt.err) || errors.Is(e, d.ErrBudget) || d.StorageStopCode(e) != tt.code || !once.Load() {
					t.Fatal("storage error", e, got.Summary)
				}
				a, e := d.Diagnose(ctx, q.Work, p.ID, "")
				if e != nil || a.Finished || a.Status != "interrupted" || a.StopCode != tt.code || a.Next != tt.next || a.StopPhase == "" || a.OutputFiles != len(got.Receipts) || got.Summary.StopSaveFailed {
					t.Fatal(a, e)
				}
				if stage == "published" && a.OutputFiles != 0 || stage == "receipt" && a.OutputFiles != 1 {
					t.Fatal(stage, a)
				}
				for i := 0; i < 2; i++ {
					r, e := d.Resume(ctx, p, g)
					if e != nil || r.Summary.StopCode != "" || r.Summary.StopSaveFailed || len(r.Receipts) != len(bodies) {
						t.Fatal(i, e, r.Summary)
					}
					for k, f := range r.Receipts {
						if !f.Verified || !bytes.Equal(read(t, target(p, f.File)), bodies[k]) {
							t.Fatal(k, f)
						}
					}
				}
				if !bytes.Equal(read(t, q.Source), data) {
					t.Fatal("input changed")
				}
			})
		}
	}
}
