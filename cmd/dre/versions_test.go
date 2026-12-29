package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"

	"github.com/zorrozou/dre/internal/selfcheck"
	"github.com/zorrozou/dre/pkg/dre"
)

func TestVersionsParity(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	work := filepath.Join(root, "work")
	if err = os.Mkdir(work, 0700); err != nil {
		t.Fatal(err)
	}
	q := dre.VersionQuery{Paths: []string{"member", "alias", "empty"}}
	args := []string{"versions", "--work", work}
	for i, body := range []string{"first", "other"} {
		src, out := filepath.Join(root, body), filepath.Join(root, body+"-out")
		if err = os.WriteFile(src, selfcheck.Image([]byte(body)), 0400); err != nil {
			t.Fatal(err)
		}
		if err = os.Mkdir(out, 0700); err != nil {
			t.Fatal(err)
		}
		p, e := dre.Plan(dre.Request{Source: src, Work: work, Output: out, Drivers: []string{"romfs"}, IncludeLive: true})
		if e != nil {
			t.Fatal(e)
		}
		if _, e = dre.Run(ctx, p, dre.Grant{PlanID: p.ID}); e != nil {
			t.Fatal(e)
		}
		st, e := dre.QueryStats(ctx, work, p.ID)
		if e != nil || !st.Finished || st.Whole != 2 {
			t.Fatal(i, e, st)
		}
		if e = os.Rename(src, src+".absent"); e != nil {
			t.Fatal(e)
		}
		if e = os.Rename(out, out+".absent"); e != nil {
			t.Fatal(e)
		}
		q.Jobs = append(q.Jobs, dre.VersionRef{JobID: p.ID, Snapshot: st.Snapshot})
		args = append(args, "--job", p.ID+"@"+st.Snapshot)
	}
	size, zero := int64(5), int64(0)
	for i, tc := range []struct {
		criteria dre.FileMatch
		flags    []string
		name     string
	}{
		{dre.FileMatch{Name: "ALIAS", IgnoreCase: true}, []string{"--name", "ALIAS", "--ignore-case"}, "alias"},
		{dre.FileMatch{MaxSize: &zero}, []string{"--max-size", "0"}, "empty"},
		{dre.FileMatch{Contains: "emb", Suffix: "er", MinSize: &size, MaxSize: &size}, []string{"--contains", "emb", "--suffix", "er", "--min-size", "5", "--max-size", "5"}, "member"},
	} {
		page, e := dre.QueryVersions(ctx, work, dre.VersionQuery{Jobs: q.Jobs, Match: &tc.criteria})
		if e != nil || page.Rows != 2 || page.Whole != 2 || len(page.Items) != 2 {
			t.Fatal(i, e, page)
		}
		for _, row := range page.Items {
			if !reflect.DeepEqual(row.Paths, []string{tc.name}) {
				t.Fatal(i, row)
			}
		}
		var buf bytes.Buffer
		if e = execute(ctx, append(append([]string(nil), args...), tc.flags...), &buf, io.Discard); e != nil {
			t.Fatal(i, e)
		}
		var got dre.VersionPage
		if e = json.Unmarshal(buf.Bytes(), &got); e != nil || !reflect.DeepEqual(page, got) {
			t.Fatal(i, e, got)
		}
	}
	for _, p := range q.Paths {
		args = append(args, "--path", p)
	}
	result, e := dre.QueryVersions(ctx, work, q)
	if e != nil || result.Rows != 4 || result.Whole != 4 || result.Contents != 3 {
		t.Fatal(e, result)
	}
	var n int
	for _, r := range result.Items {
		if r.Size == 0 {
			if len(r.Paths) != 1 || r.Paths[0] != "empty" {
				t.Fatal(r)
			}
			n++
		} else if r.Size != 5 || !reflect.DeepEqual(r.Paths, q.Paths[:2]) {
			t.Fatal(r)
		}
	}
	if n != 2 {
		t.Fatal(n)
	}
	var b bytes.Buffer
	if e = execute(ctx, args, &b, io.Discard); e != nil {
		t.Fatal(e)
	}
	var v dre.VersionPage
	if e = json.Unmarshal(b.Bytes(), &v); e != nil || !reflect.DeepEqual(result, v) {
		t.Fatal(v, e, result)
	}
	q.Brief = true
	q.Limit = 1
	for i, full := range result.Items {
		q.Offset = i
		one, err := dre.QueryVersions(ctx, work, q)
		if err != nil || len(one.Items) != 0 || len(one.Hits) != 1 || one.Whole != result.Whole || one.Contents != result.Contents || !reflect.DeepEqual(one.Sources, result.Sources) {
			t.Fatal(i, one, err)
		}
		hit := one.Hits[0]
		if hit.Source != i/2 || one.Sources[hit.Source].JobID != full.JobID || hit.CandidateID != full.CandidateID || hit.ContentGroup != full.ContentGroup || hit.Delivery != full.Delivery || hit.Stream != full.Key.Stream || !reflect.DeepEqual(hit.Paths, full.Paths) {
			t.Fatal(i, hit, full)
		}
		if i == 3 && one.Next != 0 || i < 3 && one.Next != i+1 {
			t.Fatal(one.Next)
		}
		b.Reset()
		cmd := append(append([]string(nil), args...), "--brief", "--offset", strconv.Itoa(i), "--limit", "1")
		if e = execute(ctx, cmd, &b, io.Discard); e != nil {
			t.Fatal(e)
		}
		var page dre.VersionPage
		if e = json.Unmarshal(b.Bytes(), &page); e != nil || !reflect.DeepEqual(page, one) {
			t.Fatal(e, page)
		}
	}
	b.Reset()
	if e = execute(ctx, append(append([]string(nil), args...), "--brief", "--summary"), &b, io.Discard); !errors.Is(e, dre.ErrRange) || b.Len() != 0 {
		t.Fatal(e, b.String())
	}
	q.Brief = false
	q.Limit, q.Offset = 0, 0
	cancel, stop := context.WithCancel(ctx)
	stop()
	b.Reset()
	if e = execute(cancel, args, &b, io.Discard); !errors.Is(e, context.Canceled) || b.Len() != 0 {
		t.Fatal(e)
	}
	q.Jobs[1].Snapshot = q.Jobs[0].Snapshot
	v, e = dre.QueryVersions(ctx, work, q)
	if !errors.Is(e, dre.ErrIdentity) || len(v.Sources) != 0 || len(v.Items) != 0 {
		t.Fatal(v, e)
	}
}
