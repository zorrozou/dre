package engine_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/zorrozou/dre/internal/engine"
	"github.com/zorrozou/dre/internal/job"
	"github.com/zorrozou/dre/internal/testkit"
	d "github.com/zorrozou/dre/pkg/dre"
)

func sample(t *testing.T, data []byte) d.Request {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	q := d.Request{Source: filepath.Join(dir, "img"), Output: filepath.Join(dir, "out"), Work: filepath.Join(dir, "work"), Window: 257}
	for _, dst := range []string{q.Output, q.Work} {
		if e := os.Mkdir(dst, 0700); e != nil {
			t.Fatal(e)
		}
	}
	if e := os.WriteFile(q.Source, data, 0400); e != nil {
		t.Fatal(e)
	}
	return q
}
func plan(t *testing.T, q d.Request) (d.PlanSpec, d.Grant) {
	t.Helper()
	p, e := d.Plan(q)
	if e != nil {
		t.Fatal(e)
	}
	return p, d.Grant{PlanID: p.ID}
}
func read(t *testing.T, path string) []byte {
	t.Helper()
	b, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	return b
}
func target(p d.PlanSpec, name string) string {
	return filepath.Join(p.Request.Output, job.Folder(p.ID), name)
}
func TestCrashWorker(t *testing.T) {
	key := os.Getenv("DRE_TEST_CHILD_CFG")
	if key == "" {
		return
	}
	var p d.PlanSpec
	if e := json.Unmarshal([]byte(key), &p); e != nil {
		t.Fatal(e)
	}
	if _, e := engine.Run(context.Background(), p, d.Grant{PlanID: p.ID}, false, func(at string) error {
		if os.Getenv("DRE_TEST_STOP") == at {
			os.Exit(73)
		}
		return nil
	}); e != nil {
		t.Fatal(e)
	}
	t.Fatal("hook not hit")
}
func TestProcessDeathAndReplay(t *testing.T) {
	for _, stop := range []string{"created", "batch", "validated", "reserved", "writing", "intent", "published", "receipt"} {
		for _, mode := range []string{"full", "hole"} {
			t.Run(stop+"-"+mode, func(t *testing.T) {
				body := testkit.Envelope(4272)
				input := append(make([]byte, 4095), body...)
				q := sample(t, input)
				want := 1
				if mode == "hole" {
					want = 2
					q.Gaps = []d.Span{{Offset: 4095 + 2048, Length: 1024}}
					q.AllowPartial = true
				}
				p, g := plan(t, q)
				encoded, _ := json.Marshal(p)
				child := exec.Command(os.Args[0], "-test.run=^TestCrashWorker$")
				child.Env = append(os.Environ(), "DRE_TEST_CHILD_CFG="+string(encoded), "DRE_TEST_STOP="+stop)
				out, err := child.CombinedOutput()
				var exit *exec.ExitError
				if !errors.As(err, &exit) || exit.ExitCode() != 73 {
					t.Fatalf("exit %v %s", err, out)
				}
				before, e := d.Query(q.Work, p.ID)
				if e != nil {
					t.Fatal(e)
				}
				if stop == "published" && len(before.Receipts) != 0 {
					t.Fatal("premature receipt")
				}
				ctx := context.Background()
				r, e := d.Resume(ctx, p, g)
				if e != nil {
					t.Fatal(e)
				}
				if len(r.Receipts) != want || len(r.Candidates) != 1 || r.Summary.Delivered != want || r.Summary.Unscanned != 0 {
					t.Fatal(r)
				}
				for _, rec := range r.Receipts {
					w := rec.Logical
					payload := read(t, target(p, rec.File))
					if !rec.Verified || !bytes.Equal(payload, body[w.Offset:w.End()]) {
						t.Fatal("bad recovered bytes")
					}
				}
				if mode == "hole" && (r.Summary.Written != 3248 || r.Receipts[1].Logical.Offset != 3072 || r.Summary.Status != "partial") {
					t.Fatal(r)
				}
				second, e := d.Resume(ctx, p, g)
				if e != nil || !reflect.DeepEqual(r.Receipts, second.Receipts) {
					t.Fatal(e, "duplicate or changed receipt")
				}
				files, e := os.ReadDir(target(p, ""))
				if e != nil || len(files) != want {
					t.Fatal(files, e)
				}
				if !bytes.Equal(read(t, q.Source), input) {
					t.Fatal("input changed")
				}
			})
		}
	}
}
func TestRejectCollisionAndPostDeliveryChange(t *testing.T) {
	for _, kind := range []string{"existing", "link", "changed", "absent", "redirect"} {
		t.Run(kind, func(t *testing.T) {
			q := sample(t, testkit.Envelope(4272))
			p, g := plan(t, q)
			ctx := context.Background()
			victim := filepath.Join(filepath.Dir(q.Work), "victim")
			orig := []byte("untouched")
			if err := os.WriteFile(victim, orig, 0600); err != nil {
				t.Fatal(err)
			}
			file := target(p, "lucene-0000000000000000-00000000000010b0.bin")
			if kind == "existing" || kind == "link" {
				if e := os.Mkdir(target(p, ""), 0700); e != nil {
					t.Fatal(e)
				}
				if kind == "existing" {
					if e := os.WriteFile(file, orig, 0600); e != nil {
						t.Fatal(e)
					}
				} else if e := os.Symlink(victim, file); e != nil {
					t.Skip(e)
				}
			}
			if kind == "redirect" {
				if e := os.Symlink(filepath.Dir(victim), target(p, "")); e != nil {
					t.Skip(e)
				}
			}
			r, e := d.Run(ctx, p, g)
			if kind == "changed" || kind == "absent" {
				if e != nil || len(r.Receipts) != 1 {
					t.Fatal(e, r)
				}
				if kind == "changed" {
					e = os.WriteFile(file, orig, 0600)
				} else {
					e = os.Remove(file)
				}
				if e != nil {
					t.Fatal(e)
				}
				_, e = d.Resume(ctx, p, g)
			}
			if e == nil {
				t.Fatal("unsafe delivery was accepted")
			}
			if kind == "existing" && !bytes.Equal(read(t, file), orig) {
				t.Fatal("overwrote destination")
			}
			if !bytes.Equal(read(t, victim), orig) {
				t.Fatal("wrote through link")
			}
		})
	}
}
func TestJobLockAndCancelledReplay(t *testing.T) {
	q := sample(t, testkit.Envelope(4272))
	p, g := plan(t, q)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, err := engine.Run(ctx, p, g, false, func(at string) error {
		if at == "created" {
			if _, e := d.Resume(ctx, p, g); !errors.Is(e, d.ErrBusy) {
				t.Fatalf("concurrent writer %v", e)
			}
			cancel()
		}
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	r, e := d.Resume(context.Background(), p, g)
	if e != nil || r.Summary.Written != 4272 {
		t.Fatal(r, e)
	}
}
func TestBudgetAndDirectory(t *testing.T) {
	for _, test := range []string{"output", "read", "duplicate", "directory", "range"} {
		q := sample(t, bytes.Repeat(testkit.Envelope(4272), 2))
		switch test {
		case "output":
			q.Budget.WriteBytes = 4271
		case "read":
			q.Budget.ReadBytes = 8600
		case "directory":
			q.Directory = "reports"
		case "range":
			q.Read = d.Span{Offset: 4272, Length: 4272}
		}
		p, g := plan(t, q)
		r, e := d.Run(context.Background(), p, g)
		if test == "output" || test == "read" {
			if !errors.Is(e, d.ErrBudget) || len(r.Receipts) != 0 {
				t.Fatal(test, r, e)
			}
			continue
		}
		if e != nil {
			t.Fatal(test, e)
		}
		switch test {
		case "directory":
			if r.Summary.Withheld != 2 || len(r.Receipts) != 0 {
				t.Fatal(r)
			}
		case "duplicate":
			if len(r.Receipts) != 2 || r.Receipts[0].CandidateID == r.Receipts[1].CandidateID || r.Receipts[0].SHA256 != r.Receipts[1].SHA256 {
				t.Fatal(r)
			}
		case "range":
			if len(r.Candidates) != 1 || r.Candidates[0].Region.Offset != 4272 {
				t.Fatal(r)
			}
		}
	}
}
func TestCrashAcrossBatchBoundary(t *testing.T) {
	if testing.Short() {
		t.Skip("multi-batch")
	}
	b := append(make([]byte, (4<<20)-1), testkit.Envelope(4272)...)
	q := sample(t, b)
	q.Window = 65536
	p, g := plan(t, q)
	ctx := context.Background()
	stopped := errors.New("stop")
	_, e := engine.Run(ctx, p, g, false, func(s string) error {
		if s == "batch" {
			return stopped
		}
		return nil
	})
	if !errors.Is(e, stopped) {
		t.Fatal(e)
	}
	r, e := d.Query(q.Work, p.ID)
	if e != nil || r.Summary.Scanned != 4<<20 {
		t.Fatal(e, r.Summary)
	}
	r, e = d.Resume(ctx, p, g)
	if e != nil || len(r.Receipts) != 1 {
		t.Fatal(e, r)
	}
	if !slices.Equal(read(t, target(p, r.Receipts[0].File)), testkit.Envelope(4272)) {
		t.Fatal("batch seam")
	}
}
