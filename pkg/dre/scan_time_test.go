package dre

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/zorrozou/dre/internal/engine"
)

// Run the actual planner, scan, checkpoint store and publisher. The test
// clock advances at a committed boundary instead of depending on CPU speed.
func TestTimedScanResume(t *testing.T) {
	for _, which := range []string{"discovery", "validation", "second timeout", "early validation", "late validation", "caller cancellation", "caller deadline", "save failure", "export", "preview"} {
		t.Run(which, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				root := t.TempDir()
				q := Request{Source: filepath.Join(root, "image"), Work: filepath.Join(root, "jobs"), Output: filepath.Join(root, "output"), Drivers: []string{"gzip"}, Budget: Budget{ScanSeconds: 1}}
				for _, d := range []string{q.Work, q.Output} {
					if e := os.Mkdir(d, 0700); e != nil {
						t.Fatal(e)
					}
				}
				if which == "preview" {
					q.Output = ""
					q.ReportOnly = true
				}
				var b bytes.Buffer
				b.Write(make([]byte, 4<<20))
				for n := 0; n < 70; n++ {
					g := gzip.NewWriter(&b)
					if _, e := fmt.Fprintf(g, "public synthetic record %03d", n); e != nil {
						t.Fatal(e)
					}
					if e := g.Close(); e != nil {
						t.Fatal(e)
					}
					b.Write(make([]byte, 16))
				}
				if e := os.WriteFile(q.Source, b.Bytes(), 0400); e != nil {
					t.Fatal(e)
				}
				p, e := Plan(q)
				if e != nil {
					t.Fatal(e)
				}
				g := Grant{PlanID: p.ID}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if which == "caller deadline" {
					var stop context.CancelFunc
					ctx, stop = context.WithTimeout(ctx, time.Second/2)
					defer stop()
				}
				trigger := "batch"
				switch which {
				case "validation", "preview":
					trigger = "validation-batch"
				case "export":
					trigger = "validated"
				}
				wanted := 32
				if which == "early validation" || which == "late validation" {
					trigger = "checked"
					wanted = 7
					if which == "late validation" {
						wanted = 39
					}
				}
				seen := 0
				fired := false
				saveErr := errors.New("hook failure")
				hook := func(kind string) error {
					if kind != trigger || fired {
						return nil
					}
					if kind == "checked" {
						seen++
						if seen != wanted {
							return nil
						}
					}
					fired = true
					if which == "caller cancellation" {
						cancel()
						return nil
					}
					time.Sleep(2 * time.Second)
					if which == "save failure" {
						return saveErr
					}
					return nil
				}
				run := func(resume bool) (Report, error) {
					return engine.RunWith(defaultEngine().registry, ctx, p, g, resume, hook)
				}
				r, e := run(false)
				if !fired {
					t.Fatalf("did not reach %s: %v", trigger, e)
				}
				timed := true
				switch which {
				case "export":
					if e != nil || len(r.Receipts) != 70 || r.Summary.ScanProgress.TimedOut {
						t.Fatalf("timer escaped into export: %v", e)
					}
					return
				case "caller cancellation":
					timed = false
					if !errors.Is(e, context.Canceled) {
						t.Fatal(e)
					}
				case "caller deadline":
					timed = false
					if !errors.Is(e, context.DeadlineExceeded) {
						t.Fatal(e)
					}
				case "save failure":
					timed = false
					if !errors.Is(e, saveErr) {
						t.Fatal(e)
					}
				default:
					if !errors.Is(e, ErrScanTime) || !errors.Is(e, ErrBudget) {
						t.Fatal(e)
					}
				}
				if timed != errors.Is(e, ErrScanTime) {
					t.Fatalf("wrong cause %v", e)
				}
				check := func(validation bool) {
					t.Helper()
					s := r.Summary
					stats, err := QueryStats(t.Context(), p.Request.Work, p.ID)
					if err != nil {
						t.Fatal(err)
					}
					diag, e := Diagnose(t.Context(), q.Work, p.ID, stats.Snapshot)
					if e != nil || s.ScanProgress == nil || diag.StopPhase != s.ScanProgress.Phase || diag.StopCode != stats.StopCode || diag.Finished {
						t.Fatal(e, diag)
					}
					expected := "scan_time"
					switch which {
					case "caller cancellation":
						expected = "cancelled"
					case "caller deadline":
						expected = "deadline"
					case "save failure":
						expected = "other"
					}
					if diag.StopCode != expected || diag.Unchecked != s.ScanProgress.Headers-s.ScanProgress.Checked {
						t.Fatal(expected, diag)
					}
					if timed && diag.Next != "resume_with_original_plan" {
						t.Fatal(diag)
					}
					progress := s.ScanProgress
					if progress == nil || stats.ScanProgress == nil || *stats.ScanProgress != *progress || stats.Finished || s.Delivered != 0 || s.Written != 0 || len(r.Receipts) != 0 || progress.TimedOut != timed || progress.Seconds != 1 || (s.Status == "budget_exhausted") != timed {
						t.Fatalf("checkpoint %v %+v", s.Status, progress)
					}
					if validation {
						if s.Unscanned != 0 || progress.Phase != "validate" || progress.NextOffset != int64(b.Len()) || progress.Checked != wanted || progress.Headers != 70 || len(r.Candidates) != wanted {
							t.Fatalf("validation %+v", progress)
						}
					} else if progress.Phase != "scan" || progress.NextOffset != 4<<20 || progress.Checked != 0 || progress.Headers != 0 || s.Unscanned != int64(b.Len())-4<<20 {
						t.Fatalf("discovery %+v", progress)
					}
					if q.Output != "" {
						entries, err := os.ReadDir(q.Output)
						if err != nil || len(entries) > 0 {
							t.Fatalf("premature output %v %v", entries, err)
						}
					}
				}
				check(trigger == "validation-batch" || trigger == "checked")
				if which == "second timeout" {
					fired = false
					trigger = "validation-batch"
					r, e = run(true)
					if !fired || !errors.Is(e, ErrScanTime) {
						t.Fatal(e)
					}
					check(true)
				}
				old := r.Summary.ReadBytes
				r, e = Resume(t.Context(), p, g)
				if e != nil {
					t.Fatal(e)
				}
				s := r.Summary
				diag, err := Diagnose(t.Context(), q.Work, p.ID, "")
				if err != nil || !diag.Finished || diag.StopCode != "" || diag.StopPhase != "" || diag.Unchecked != 0 {
					t.Fatal(err, diag)
				}
				if s.ScanProgress == nil || s.ScanProgress.TimedOut || s.ScanProgress.Phase != "done" || s.ScanProgress.Checked != 70 || s.ScanProgress.Headers != 70 || len(r.Candidates) != 70 || s.ReadBytes <= old {
					t.Fatalf("resume %+v", s.ScanProgress)
				}
				if q.ReportOnly {
					if s.Preview == nil || s.Preview.Files != 70 || s.Written != 0 || len(r.Receipts) != 0 {
						t.Fatal("wrong preview")
					}
				} else {
					if s.Delivered != 70 || len(r.Receipts) != 70 {
						t.Fatalf("receipts %d", len(r.Receipts))
					}
					for _, rec := range r.Receipts {
						if !rec.Verified {
							t.Fatal("unverified delivery")
						}
					}
				}
			})
		})
	}
}
