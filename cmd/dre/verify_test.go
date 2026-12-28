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
	"testing"

	"github.com/zorrozou/dre/pkg/dre"
)

func TestOfflineAPIAndCLI(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	q := dre.Request{Source: filepath.Join(root, "disk"), Work: filepath.Join(root, "work"), Output: filepath.Join(root, "target"), Drivers: []string{"gzip"}}
	for _, path := range []string{q.Work, q.Output} {
		if e := os.Mkdir(path, 0700); e != nil {
			t.Fatal(e)
		}
	}
	var image bytes.Buffer
	z := gzip.NewWriter(&image)
	if _, e := z.Write(bytes.Repeat([]byte("not original evidence"), 300)); e != nil {
		t.Fatal(e)
	}
	if e := z.Close(); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(q.Source, bytes.Repeat(image.Bytes(), 5), 0400); e != nil {
		t.Fatal(e)
	}
	p, e := dre.Plan(q)
	if e != nil {
		t.Fatal(e)
	}
	g := dre.Grant{PlanID: p.ID}
	original, e := dre.Run(ctx, p, g)
	if e != nil || len(original.Receipts) != 5 {
		t.Fatal(original.Summary, e)
	}
	if e = os.Rename(q.Source, filepath.Join(root, "offline")); e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(root, "plan.json")
	data, e := json.Marshal(p)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(path, data, 0400); e != nil {
		t.Fatal(e)
	}
	before, e := dre.QueryStats(ctx, q.Work, p.ID)
	if e != nil {
		t.Fatal(e)
	}
	spec := dre.VerifyOptions{Snapshot: before.Snapshot, Details: true}
	cancelled, stop := context.WithCancel(ctx)
	stop()
	if r, e := dre.Verify(cancelled, p, g, spec); !errors.Is(e, context.Canceled) || r.AllVerified {
		t.Fatal(r, e)
	}
	if r, e := dre.Verify(ctx, p, dre.Grant{}, spec); !errors.Is(e, dre.ErrGrant) || r.AllVerified {
		t.Fatal(r, e)
	}
	args := []string{"verify", "--plan", path, "--approve", p.ID, "--snapshot", before.Snapshot, "--details"}
	for n := range 3 {
		if n == 1 {
			src := filepath.Join(q.Output, "job-"+p.ID, original.Receipts[1].File)
			if e := os.WriteFile(src, []byte("different"), 0600); e != nil {
				t.Fatal(e)
			}
		}
		if n == 2 {
			args = append(args, "--max-bytes", "1")
			spec.MaxBytes = 1
		}
		want, e := dre.Verify(ctx, p, g, spec)
		if e != nil {
			t.Fatal(e)
		}
		var out bytes.Buffer
		err := execute(ctx, args, &out, io.Discard)
		if n == 0 && (err != nil || !want.AllVerified) || n == 1 && (err != verifyExit(2) || want.Issues["different_size"] != 1) || n == 2 && (err != verifyExit(3) || want.Checked != 0) {
			t.Fatal(n, err, want)
		}
		var got dre.VerifyResult
		if e := json.Unmarshal(out.Bytes(), &got); e != nil || !reflect.DeepEqual(got, want) {
			t.Fatal(e, got, want)
		}
	}
	after, e := dre.QueryStats(ctx, q.Work, p.ID)
	if e != nil || !reflect.DeepEqual(after, before) {
		t.Fatal(e, "changed stored stats")
	}
}
