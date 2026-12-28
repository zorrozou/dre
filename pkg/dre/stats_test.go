package dre

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"strings"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/job"
)

func sampleCheckpoint() *job.State {
	id := strings.Repeat("a", 64)
	x := Candidate{Driver: "entry", ID: "entry-1", Grade: "partial", Disposition: "fragments",
		ViewID: "v", Region: Span{Offset: 32, Length: 7}, Readable: 5}
	a := Receipt{File: "a.bin", CandidateID: x.ID, SHA256: id, Verified: true, Logical: Span{Length: 2}}
	b := a
	b.File = "b.bin"
	b.Logical = Span{Offset: 4, Length: 3}
	return &job.State{Phase: "done", Report: Report{Summary: Summary{
		JobID: id, Status: "partial", Candidates: 1, Delivered: 2, Written: 5,
		Gaps: []Span{{Offset: 34, Length: 2}}},
		Candidates: []Candidate{x}, Receipts: []Receipt{a, b}}}
}

func TestSnapshotChecks(t *testing.T) {
	ctx := t.Context()
	seal := strings.Repeat("a", 64)
	p, e := summarize(ctx, sampleCheckpoint(), seal)
	if e != nil || p.stats.Files != 2 || p.stats.Delivered != 1 || p.stats.Whole != 0 || p.stats.GapBytes != 2 {
		t.Fatal(p.stats, e)
	}
	for name, bad := range map[string]func(*job.State){
		"candidate count": func(s *job.State) { s.Report.Summary.Candidates++ },
		"orphan":          func(s *job.State) { s.Report.Receipts[0].CandidateID = "unknown" },
		"unverified":      func(s *job.State) { s.Report.Receipts[0].Verified = false },
		"overlap":         func(s *job.State) { s.Report.Receipts[1].Logical.Offset = 1 },
		"overflow":        func(s *job.State) { s.Report.Receipts[0].Logical.Offset = math.MaxInt64 },
		"staged as final": func(s *job.State) { s.Pending = &job.Pending{} },
		"gap overlap":     func(s *job.State) { s.Report.Summary.Gaps = append(s.Report.Summary.Gaps, Span{Offset: 35, Length: 1}) },
		"wrong file":      func(s *job.State) { s.Report.Receipts[1].File = "a.bin" },
		"duplicate candidate": func(s *job.State) {
			s.Report.Candidates = append(s.Report.Candidates, s.Report.Candidates[0])
			s.Report.Summary.Candidates++
		},
		"raw accounting": func(s *job.State) { s.Report.Summary.RawFiles = 1 },
		"grade":          func(s *job.State) { s.Report.Candidates[0].Grade = "a\nmessage" },
		"raw item": func(s *job.State) {
			s.Plan.Request.RawBlockSize = 512
			s.Report.Summary.RawFiles = 1
			s.Report.RawFragments = &c.RawReport{RawSummary: c.RawSummary{BlockSize: 512}, Receipts: []Receipt{s.Report.Receipts[0]}}
			s.Phase = "export"
			s.Report.Summary.Status = "exporting"
		},
		"missing streams": func(s *job.State) { s.Report.Summary.StreamRecords++ },
		"unaccounted":     func(s *job.State) { s.Report.Summary.Written++ },
		"suppressed":      func(s *job.State) { s.Report.Candidates[0].NestedReportOnly = true },
		"withheld":        func(s *job.State) { s.Report.Candidates[0].Disposition = "withheld" },
		"bad digest":      func(s *job.State) { s.Report.Receipts[0].SHA256 = "x" },
	} {
		t.Run(name, func(t *testing.T) {
			s := sampleCheckpoint()
			bad(s)
			if _, e := summarize(ctx, s, seal); !errors.Is(e, ErrCorrupt) {
				t.Fatal(e)
			}
		})
	}
	s := sampleCheckpoint()
	s.Report.Receipts = s.Report.Receipts[:1]
	s.Report.Summary.Delivered = 1
	s.Report.Summary.Written = 2
	if _, err := summarize(ctx, s, seal); err == nil {
		t.Fatal("finished snapshot missing a fragment")
	}
	s.Phase = "export"
	s.Report.Summary.Status = "exporting"
	partial, err := summarize(ctx, s, seal)
	if err != nil || partial.stats.Finished || partial.stats.Files != 1 || partial.stats.Written != 2 {
		t.Fatal(err)
	}
}

type writeFunc func([]byte) (int, error)

func (f writeFunc) Write(b []byte) (int, error) { return f(b) }

func TestSnapshotOutputErrors(t *testing.T) {
	ctx := t.Context()
	p, e := summarize(ctx, sampleCheckpoint(), strings.Repeat("b", 64))
	if e != nil {
		t.Fatal(e)
	}
	q := JSONLQuery{Limit: 1}
	stop := errors.New("stop")
	for fail := 1; fail <= 3; fail++ {
		lines := 0
		e := p.writePage(ctx, writeFunc(func(b []byte) (int, error) {
			lines++
			if lines == fail {
				return 0, stop
			}
			return len(b), nil
		}), q)
		if !errors.Is(e, stop) || lines != fail {
			t.Fatal(lines, e)
		}
	}
	if e := p.writePage(ctx, writeFunc(func(b []byte) (int, error) { return len(b) - 1, nil }), q); !errors.Is(e, io.ErrShortWrite) {
		t.Fatal(e)
	}
	cancelCtx, cancel := context.WithCancel(ctx)
	var buf bytes.Buffer
	e = p.writePage(cancelCtx, writeFunc(func(b []byte) (int, error) {
		cancel()
		return buf.Write(b)
	}), q)
	cancel()
	if !errors.Is(e, context.Canceled) || bytes.Count(buf.Bytes(), []byte("\n")) != 1 || bytes.Contains(buf.Bytes(), []byte(`"event":"end"`)) {
		t.Fatal(e)
	}
	if _, e := QueryStats(cancelCtx, "", ""); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if e := QueryJSONL(cancelCtx, &buf, "", "", q); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	for _, q := range []JSONLQuery{{Grade: "/"}, {Driver: "a\nb"}, {Offset: -1}, {Limit: 257}, {Snapshot: "bad"}} {
		if e := QueryJSONL(ctx, io.Discard, "", "", q); !errors.Is(e, ErrRange) {
			t.Fatal(e)
		}
	}
}
