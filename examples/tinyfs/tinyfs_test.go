package tinyfs_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/zorrozou/dre/examples/tinyfs"
	"github.com/zorrozou/dre/pkg/dre"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// This writer does not use the parser. It deliberately shares the bytes of
// object 7 between two snapshots and gives distinct files the same name.
func fixture() []byte {
	b := make([]byte, 1024)
	copy(b, "TFS1")
	binary.LittleEndian.PutUint32(b[4:], 5)
	binary.LittleEndian.PutUint64(b[8:], 42)
	row := func(i int, status byte, id, gen, snapshot, off, n uint32, path string) {
		r := b[16+i*96:]
		r[0] = status
		r[1] = byte(len(path))
		for j, x := range []uint32{id, gen, snapshot, off, n} {
			binary.LittleEndian.PutUint32(r[4+j*4:], x)
		}
		copy(r[24:], path)
	}
	row(0, 1, 7, 1, 10, 512, 8, "docs/a")
	row(1, 3, 7, 1, 11, 512, 8, "docs/a")
	row(2, 1, 9, 2, 0, 0, 0, "docs/empty")
	row(3, 2, 8, 3, 0, 528, 4, "docs/current")
	row(4, 1, 10, 4, 0, 536, 5, "docs2/other")
	copy(b[512:], "original")
	copy(b[528:], "live")
	copy(b[536:], "other")
	return b
}
func request(t *testing.T, b []byte) dre.Request {
	t.Helper()
	dir, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	q := dre.Request{Source: filepath.Join(dir, "image"), Work: filepath.Join(dir, "work"), Output: filepath.Join(dir, "out"), Drivers: []string{"tinyfs"}}
	for _, path := range []string{q.Work, q.Output} {
		if e = os.Mkdir(path, 0700); e != nil {
			t.Fatal(e)
		}
	}
	if e = os.WriteFile(q.Source, b, 0400); e != nil {
		t.Fatal(e)
	}
	return q
}

func TestPublicDriver(t *testing.T) {
	eng, e := dre.New(tinyfs.Driver{})
	if e != nil {
		t.Fatal(e)
	}
	for _, test := range []string{"deleted", "directory", "live", "gapped", "unreadable-row", "partition", "not-matched"} {
		t.Run(test, func(t *testing.T) {
			data := fixture()
			offset := 0
			if test == "partition" {
				offset = 331
				data = append(make([]byte, offset), data...)
			}
			if test == "not-matched" {
				data[0] = 0
			}
			q := request(t, data)
			expected := []string{"original", "original", "", "other"}
			switch test {
			case "directory":
				q.Directory = "docs"
				expected = expected[:3]
			case "live":
				q.IncludeLive = true
				expected = []string{"original", "original", "", "live", "other"}
			case "gapped":
				q.AllowPartial = true
				q.Gaps = []dre.Span{{Offset: 515, Length: 3}}
				expected = []string{"ori", "al", "ori", "al", "", "other"}
			case "unreadable-row":
				q.Gaps = []dre.Span{{Offset: 17, Length: 3}}
				expected = expected[1:]
			case "partition":
				q.Read = dre.Span{Offset: int64(offset), Length: 1024}
			case "not-matched":
				expected = nil
			}
			p, e := eng.Plan(q)
			if e != nil {
				t.Fatal(e)
			}
			ctx := context.Background()
			g := dre.Grant{PlanID: p.ID}
			r, e := eng.Run(ctx, p, g)
			if e != nil || len(r.Receipts) != len(expected) || len(r.Filesystems) != 1 {
				t.Fatalf("%s: %v %v %v", test, e, r.Summary, r.Filesystems)
			}
			info := r.Filesystems[0]
			if test == "not-matched" {
				if info.Status != "not_matched" {
					t.Fatal(info)
				}
				return
			}
			if info.Cursor != 5 || info.Batches != 3 || info.Probe.VolumeID != "2a" {
				t.Fatal(info)
			}
			if (r.Summary.Status == "partial") != (test == "gapped" || test == "unreadable-row") {
				t.Fatal(r.Summary)
			}
			if test != "unreadable-row" {
				if r.Candidates[0].ID == r.Candidates[1].ID || r.Candidates[0].Content[0].Physical != int64(512+offset) {
					t.Fatal("wrong snapshot or physical offsets")
				}
			}
			for i, rec := range r.Receipts {
				body, e := os.ReadFile(filepath.Join(q.Output, "job-"+p.ID, rec.File))
				if e != nil || string(body) != expected[i] || !rec.Verified {
					t.Fatal(e, i, body, rec)
				}
			}
			after, e := eng.Resume(ctx, p, g)
			if e != nil || !reflect.DeepEqual(after.Receipts, r.Receipts) || !reflect.DeepEqual(after.Filesystems, r.Filesystems) {
				t.Fatal("replay", e)
			}
			b, e := os.ReadFile(q.Source)
			if e != nil || !bytes.Equal(data, b) {
				t.Fatal("source changed")
			}
		})
	}
}

type renamed struct{ tinyfs.Driver }

func (renamed) Spec() f.Spec { return f.Spec{Name: "tinyfs", Version: "2"} }
func TestIsolation(t *testing.T) {
	if _, e := dre.New(tinyfs.Driver{}, renamed{}); e == nil {
		t.Fatal("duplicate")
	}
	a, _ := dre.New(tinyfs.Driver{})
	b, _ := dre.New(renamed{})
	q := request(t, fixture())
	if _, e := dre.Plan(q); e == nil {
		t.Fatal("unregistered module")
	}
	p, e := a.Plan(q)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = b.Run(context.Background(), p, dre.Grant{PlanID: p.ID}); !errors.Is(e, dre.ErrIdentity) {
		t.Fatal(e)
	}
}
func TestMalformedRecord(t *testing.T) {
	for _, mode := range []string{"overflow", "traversal", "duplicate"} {
		data := fixture()
		switch mode {
		case "overflow":
			binary.LittleEndian.PutUint32(data[32:], 0xffffffff)
		case "traversal":
			copy(data[40:], "../bad")
		case "duplicate":
			copy(data[112:208], data[16:112])
		}
		q := request(t, data)
		eng, _ := dre.New(tinyfs.Driver{})
		p, e := eng.Plan(q)
		if e != nil {
			t.Fatal(e)
		}
		r, e := eng.Run(context.Background(), p, dre.Grant{PlanID: p.ID})
		if e == nil || len(r.Receipts) > 0 {
			t.Fatal(mode, e, r)
		}
	}
}

// Two snapshots share physical bytes but have independent receipts. Here
// restoring one 3-byte gap covers 6 logical bytes across those snapshots.
func TestComparePublishedRanges(t *testing.T) {
	eng, e := dre.New(tinyfs.Driver{})
	if e != nil {
		t.Fatal(e)
	}
	q := request(t, fixture())
	q.AllowPartial = true
	run := func(gaps []dre.Span) string {
		q.Gaps = gaps
		p, e := eng.Plan(q)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = eng.Run(t.Context(), p, dre.Grant{PlanID: p.ID}); e != nil {
			t.Fatal(e)
		}
		return p.ID
	}
	first := run([]dre.Span{{Offset: 515, Length: 3}})
	second := run(nil)
	if e := os.Rename(q.Source, q.Source+".offline"); e != nil {
		t.Fatal(e)
	}
	page, e := dre.QueryComparison(t.Context(), q.Work, first, second, dre.CompareQuery{Limit: 1})
	if e != nil || page.Rows != 4 || len(page.Items) != 1 || page.Next != 1 {
		t.Fatal(e, page)
	}
	totals := page.Counts
	if totals.NewlyWhole != 2 || totals.Before.Whole != 2 || totals.After.Whole != 4 ||
		totals.Bytes != (dre.CoverageChange{Added: 6, Equal: 5, Unresolved: 10}) {
		t.Fatal(totals)
	}
	reversed, e := dre.QueryComparison(t.Context(), q.Work, second, first, dre.CompareQuery{Summary: true})
	if e != nil || reversed.Counts.NoLongerWhole != 2 || reversed.Counts.Bytes.Removed != 6 || len(reversed.Items) != 0 {
		t.Fatal(e, reversed)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := dre.QueryComparison(ctx, "", "", "", dre.CompareQuery{}); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
