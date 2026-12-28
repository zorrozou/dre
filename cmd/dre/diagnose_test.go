package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/zorrozou/dre/pkg/dre"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestDiagnosisParity(t *testing.T) {
	root := t.TempDir()
	q := dre.Request{Source: filepath.Join(root, "image"), Work: filepath.Join(root, "work"), Drivers: []string{"gzip"}, ReportOnly: true, PreviewBudget: 8}
	if e := os.Mkdir(q.Work, 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(q.Source, []byte("plain synthetic example"), 0400); e != nil {
		t.Fatal(e)
	}
	p, e := dre.Plan(q)
	if e != nil {
		t.Fatal(e)
	}
	ctx := t.Context()
	if _, e = dre.Run(ctx, p, dre.Grant{PlanID: p.ID}); e != nil {
		t.Fatal(e)
	}
	if e = os.Rename(q.Source, filepath.Join(root, "unavailable")); e != nil {
		t.Fatal(e)
	}
	result, e := dre.Diagnose(ctx, q.Work, p.ID, "")
	if e != nil || result.JobID != p.ID || !result.Finished || result.Phase != "done" || result.Candidates != 0 || result.Whole != 0 {
		t.Fatal(e, result)
	}
	if result.Next != "review_estimate" {
		t.Fatal("no sampling without a candidate", result)
	}
	var out bytes.Buffer
	args := []string{"diagnose", "--work", q.Work, "--job", p.ID, "--snapshot", result.Snapshot}
	if e := execute(ctx, args, &out, io.Discard); e != nil {
		t.Fatal(e)
	}
	var got dre.JobDiagnosis
	if e = json.Unmarshal(out.Bytes(), &got); e != nil || !reflect.DeepEqual(got, result) {
		t.Fatal(got, e, result)
	}
	child, stop := context.WithCancel(ctx)
	stop()
	out.Reset()
	if e := execute(child, args, &out, io.Discard); !errors.Is(e, context.Canceled) || out.Len() != 0 {
		t.Fatal(e, out.Len())
	}
}
