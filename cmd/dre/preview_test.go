package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"

	"github.com/zorrozou/dre/pkg/dre"
)

func TestSampleAPIAndCLI(t *testing.T) {
	dir := t.TempDir()
	var w bytes.Buffer
	z := gzip.NewWriter(&w)
	if _, e := z.Write(bytes.Repeat([]byte("synthetic\x00"), 500)); e != nil {
		t.Fatal(e)
	}
	if e := z.Close(); e != nil {
		t.Fatal(e)
	}
	q := dre.Request{Source: filepath.Join(dir, "raw"), Work: filepath.Join(dir, "jobs"), Drivers: []string{"gzip"}, ReportOnly: true, PreviewBudget: 48}
	if e := os.Mkdir(q.Work, 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(q.Source, w.Bytes(), 0400); e != nil {
		t.Fatal(e)
	}
	p, e := dre.Plan(q)
	if e != nil {
		t.Fatal(e)
	}
	plan := filepath.Join(dir, "p.json")
	raw, e := json.Marshal(p)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(plan, raw, 0600); e != nil {
		t.Fatal(e)
	}
	g := dre.Grant{PlanID: p.ID}
	ctx := t.Context()
	r, e := dre.Run(ctx, p, g)
	if e != nil || len(r.Candidates) != 1 {
		t.Fatal(e, r.Summary)
	}
	id := r.Candidates[0].ID
	items := []dre.SampleRange{{CandidateID: id, Logical: dre.Span{Offset: 3, Length: 16}}}
	stats := func() dre.JobStats {
		s, e := dre.QueryStats(ctx, q.Work, p.ID)
		if e != nil {
			t.Fatal(e)
		}
		return s
	}
	a := stats()
	cancelled, stop := context.WithCancel(ctx)
	stop()
	if b, e := dre.ReadSamples(cancelled, p, g, a.Snapshot, items); !errors.Is(e, context.Canceled) || b.Samples != nil {
		t.Fatal(b, e)
	}
	if b, e := dre.ReadSamples(ctx, p, dre.Grant{}, a.Snapshot, items); !errors.Is(e, dre.ErrGrant) || b.Samples != nil {
		t.Fatal(b, e)
	}
	if stats().Snapshot != a.Snapshot {
		t.Fatal("rejected request changed job")
	}
	first, e := dre.ReadSamples(ctx, p, g, a.Snapshot, items)
	if e != nil || first.FromSnapshot != a.Snapshot || len(first.Samples) != 1 || !bytes.Equal(first.Samples[0].Bytes, w.Bytes()[3:19]) {
		t.Fatal(first, e)
	}
	b := stats()
	args := []string{"preview", "--plan", plan, "--approve", p.ID, "--snapshot", b.Snapshot, "--take", id + "@3:16"}
	var out bytes.Buffer
	if e = execute(ctx, args, &out, io.Discard); e != nil {
		t.Fatal(e)
	}
	var second dre.SampleResponse
	if e = json.Unmarshal(out.Bytes(), &second); e != nil {
		t.Fatal(e)
	}
	if second.JobID != p.ID || second.FromSnapshot != b.Snapshot || second.ReadBytes != first.ReadBytes ||
		second.Usage != (dre.PreviewUsage{Limit: 48, Used: 32, Calls: 2}) || !reflect.DeepEqual(second.Samples, first.Samples) {
		t.Fatal(second)
	}
	out.Reset()
	if e = execute(ctx, args, &out, io.Discard); !errors.Is(e, dre.ErrIdentity) || out.Len() != 0 {
		t.Fatal("stale", e, out.Len())
	}
	app, e := dre.New()
	if e != nil {
		t.Fatal(e)
	}
	// Same snapshot, simultaneous attempts. The job lock serializes
	// the check, source verification, and charge before returning bytes.
	c := stats()
	type outcome struct {
		v   dre.SampleResponse
		err error
	}
	results := make(chan outcome, 12)
	gate := make(chan struct{})
	var ready sync.WaitGroup
	for range cap(results) {
		ready.Add(1)
		go func() {
			ready.Done()
			<-gate
			v, e := app.ReadSamples(ctx, p, g, c.Snapshot, items)
			results <- outcome{v, e}
		}()
	}
	ready.Wait()
	close(gate)
	wins := 0
	for range cap(results) {
		a := <-results
		if a.err == nil {
			if !reflect.DeepEqual(first.Samples, a.v.Samples) {
				t.Fatal(a)
			}
			wins++
		} else if a.v.Samples != nil || (!errors.Is(a.err, dre.ErrIdentity) && !errors.Is(a.err, dre.ErrBusy)) {
			t.Fatal(a)
		}
	}
	if wins != 1 || *stats().PreviewUsage != (dre.PreviewUsage{Limit: 48, Used: 48, Calls: 3}) {
		t.Fatal(wins, stats())
	}
}
