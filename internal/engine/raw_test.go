package engine_test

import (
	"bytes"
	"errors"
	"os"
	"reflect"
	"syscall"
	"testing"

	"github.com/zorrozou/dre/internal/engine"
	"github.com/zorrozou/dre/internal/job"
	"github.com/zorrozou/dre/internal/testkit"
	d "github.com/zorrozou/dre/pkg/dre"
)

func TestMixedRawReceipts(t *testing.T) {
	body := testkit.Envelope(4272)
	q := sample(t, append(make([]byte, 1024), body...))
	q.RawBlockSize = 1024
	q.Drivers = []string{"lucene"}
	p, g := plan(t, q)
	n := 0
	failed, err := engine.Run(t.Context(), p, g, false, func(stage string) error {
		if stage == "writing" {
			n++
			if n == 2 {
				return syscall.ENOSPC
			}
		}
		return nil
	})
	if !errors.Is(err, syscall.ENOSPC) || len(failed.Receipts) != 1 || failed.RawFragments == nil || len(failed.RawFragments.Receipts) != 0 {
		t.Fatal(failed.Summary, err)
	}
	copyPath := target(p, failed.Receipts[0].File)
	before, e := os.Stat(copyPath)
	if e != nil {
		t.Fatal(e)
	}
	report, e := d.Resume(t.Context(), p, g)
	if e != nil {
		t.Fatal(e)
	}
	after, e := os.Stat(copyPath)
	if e != nil || !os.SameFile(before, after) || !bytes.Equal(read(t, copyPath), body) {
		t.Fatal(e)
	}
	r := report.RawFragments
	if r == nil || len(r.Receipts) != 3 || report.Summary.RawFiles != 3 || report.Summary.Delivered != 1 || report.Summary.Written != report.Summary.RawWritten+int64(len(body)) {
		t.Fatal(report.Summary)
	}
	if !bytes.Equal(read(t, target(p, "RAW_FRAGMENTS.bin")), body) || string(read(t, target(p, "RAW_FRAGMENTS.idx"))) != "1 0\n2 1024\n3 2048\n4 3072\n5 4096\n" {
		t.Fatal("header or suffix missing")
	}
	again, e := d.Resume(t.Context(), p, g)
	if e != nil || !reflect.DeepEqual(again.RawFragments, r) || !reflect.DeepEqual(again.Receipts, report.Receipts) {
		t.Fatal(e)
	}
}

func TestRawReceiptIdentity(t *testing.T) {
	for name, alter := range map[string]func(*d.Report){
		"removed": func(r *d.Report) { r.RawFragments = nil },
		"size":    func(r *d.Report) { r.RawFragments.DataBytes++ },
		"view":    func(r *d.Report) { r.RawFragments.ViewID = "other" },
		"offset":  func(r *d.Report) { r.RawFragments.Region.Offset++ },
		"index":   func(r *d.Report) { r.RawFragments.Receipts[1].SHA256 = r.RawFragments.Receipts[0].SHA256 },
		"name":    func(r *d.Report) { r.RawFragments.Receipts[0].File = "RAW_FRAGMENTS.idx" },
		"prefix":  func(r *d.Report) { r.RawFragments.Receipts = r.RawFragments.Receipts[:1] },
		"grant":   func(r *d.Report) { r.Summary.Written-- },
		"pieces":  func(r *d.Report) { r.Summary.RawFiles++ },
		"total":   func(r *d.Report) { r.Summary.RawWritten++ },
	} {
		t.Run(name, func(t *testing.T) {
			q := sample(t, bytes.Repeat([]byte{7}, 3521))
			q.RawBlockSize = 4096
			p, g := plan(t, q)
			if _, e := d.Run(t.Context(), p, g); e != nil {
				t.Fatal(e)
			}
			st, e := job.Open(q.Work, p.WorkObject, p.ID, true, false)
			if e != nil {
				t.Fatal(e)
			}
			s, e := st.Load(p.ID)
			if e != nil {
				t.Fatal(e)
			}
			alter(&s.Report)
			if e = st.Save(s); e != nil {
				t.Fatal(e)
			}
			st.Close()
			if _, e = d.Resume(t.Context(), p, g); e == nil {
				t.Fatal("resumed changed state")
			}
			if !bytes.Equal(read(t, q.Source), read(t, target(p, "RAW_FRAGMENTS.bin"))) {
				t.Fatal("delivery changed")
			}
		})
	}
}

func TestRawMixedBudget(t *testing.T) {
	body := testkit.Envelope(4272)
	q := sample(t, body)
	q.Drivers = []string{"lucene"}
	q.RawBlockSize = 512
	q.Budget.WriteBytes = 2 * int64(len(body))
	p, g := plan(t, q)
	r, e := d.Run(t.Context(), p, g)
	if !errors.Is(e, d.ErrBudget) || r.Summary.Written != 0 || r.Summary.RawFiles != 0 || len(r.Receipts) > 0 {
		t.Fatal(e, r.Summary)
	}
	if files, e := os.ReadDir(q.Output); e != nil || len(files) != 0 {
		t.Fatal("wrote before checking whole pack", e)
	}
}
