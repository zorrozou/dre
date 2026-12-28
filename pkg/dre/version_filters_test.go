package dre_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	d "github.com/zorrozou/dre/pkg/dre"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type filterFixture struct{}

func (filterFixture) Spec() f.Spec { return f.Spec{Name: "versionfixture", Version: "test/1"} }
func (filterFixture) Probe(context.Context, f.Volume) (f.Probe, error) {
	return f.Probe{Matched: true, VolumeID: "one"}, nil
}
func (filterFixture) Open(context.Context, f.Volume, f.Probe) (f.Scanner, error) {
	return f.ScanFunc(func(ctx context.Context, cursor uint64, limit int) (f.Batch, error) {
		if limit <= 0 || cursor >= 6 {
			return f.Batch{}, f.ErrRange
		}
		batch := f.Batch{}
		for cursor < 6 && len(batch.Objects) < limit {
			status := []string{f.Live, f.Deleted, f.Historical}[cursor/2]
			name := ""
			if cursor%2 != 0 {
				name = "附注"
			}
			visibility := f.Deleted
			if status == f.Live {
				visibility = f.Visible
			}
			o := f.Object{Key: f.Key{Volume: "one", Object: "42", Generation: status, Stream: name}, Size: 1, Status: status,
				Links: []f.Link{{Path: "dir/one", Proven: true, Reason: "fixture", Visibility: visibility}, {Path: "dir/two", Visibility: f.Unknown, Reason: "hint"}},
				Runs:  []f.Run{{Span: f.Span{Length: 1}, Physical: int64(cursor), Member: "data", State: f.Data}}}
			batch.Objects = append(batch.Objects, o)
			cursor++
		}
		batch.Next = cursor
		batch.Done = cursor == 6
		return batch, nil
	}), nil
}
func TestVersionFilters(t *testing.T) {
	ctx := t.Context()
	root, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	q := d.Request{Source: filepath.Join(root, "input"), Work: filepath.Join(root, "jobs"), Output: filepath.Join(root, "out"), Drivers: []string{"versionfixture"}, IncludeLive: true, Directory: "dir"}
	if e = os.WriteFile(q.Source, []byte("abcdef"), 0400); e != nil {
		t.Fatal(e)
	}
	for _, dir := range []string{q.Work, q.Output} {
		if e = os.Mkdir(dir, 0700); e != nil {
			t.Fatal(e)
		}
	}
	eng, e := d.New(filterFixture{})
	if e != nil {
		t.Fatal(e)
	}
	p, e := eng.Plan(q)
	if e != nil {
		t.Fatal(e)
	}
	r, e := eng.Run(ctx, p, d.Grant{PlanID: p.ID})
	if e != nil || len(r.Receipts) != 6 {
		t.Fatal(e, r.Summary)
	}
	query := d.VersionQuery{Jobs: []d.VersionRef{{JobID: p.ID}}, Paths: []string{"dir/one", "dir/two"}}
	empty, name := "", "附注"
	for _, status := range []string{"", f.Live, f.Deleted, f.Historical} {
		for _, stream := range []*string{nil, &empty, &name} {
			query.Status, query.Stream = status, stream
			want := 6
			if stream != nil {
				want /= 2
			}
			if status != "" {
				want /= 3
			}
			a, e := d.QueryVersions(ctx, q.Work, query)
			if e != nil || a.Rows != want || a.Whole != want || a.Contents != want || a.SnapshotLive != 0 || len(a.Items) != want {
				t.Fatal(e, a)
			}
			for _, row := range a.Items {
				if len(row.Paths) != 1 || row.Paths[0] != "dir/one" || status != "" && row.Status != status || stream != nil && row.Key.Stream != *stream {
					t.Fatal(row)
				}
			}
		}
	}
	for _, s := range []string{strings.Repeat("a", 1025), "a\x00", string([]byte{0xff})} {
		query.Stream = &s
		if _, e = d.QueryVersions(ctx, q.Work, query); !errors.Is(e, d.ErrRange) {
			t.Fatal(e)
		}
	}
	query.Stream = nil
	query.Status = "unsupported"
	if _, e = d.QueryVersions(ctx, q.Work, query); !errors.Is(e, d.ErrRange) {
		t.Fatal(e)
	}
}
