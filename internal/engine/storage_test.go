package engine_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/zorrozou/dre/internal/engine"
	"github.com/zorrozou/dre/internal/testkit"
	d "github.com/zorrozou/dre/pkg/dre"
)

func splitRequest(t *testing.T) (d.Request, []byte) {
	t.Helper()
	b := testkit.Envelope(4272)
	prefix := bytes.Repeat([]byte{'z'}, 83)
	left := append(slices.Clone(prefix), b[:1907]...)
	right := append([]byte("ignored padding"), b[1907:]...)
	q := sample(t, left)
	path := filepath.Join(filepath.Dir(q.Source), "second")
	if err := os.WriteFile(path, right, 0400); err != nil {
		t.Fatal(err)
	}
	q.Storage = &d.Storage{Members: []d.MemberSpec{
		{ID: "right", Path: path, Read: d.Span{Offset: 15}},
		{ID: "left", Path: q.Source, Read: d.Span{Offset: 19}},
	}, Views: []d.LayerSpec{{Kind: "slice", ID: "target", Inputs: []string{"whole"}, Offset: 64, Length: 4272}, {Kind: "linear", ID: "whole", Inputs: []string{"left", "right"}}}, Target: "target"}
	q.Source = ""
	return q, b
}
func TestMultiMemberGrant(t *testing.T) {
	q, b := splitRequest(t)
	p, grant := plan(t, q)
	slices.Reverse(q.Storage.Members)
	slices.Reverse(q.Storage.Views)
	copyPlan, _ := plan(t, q)
	if p.ID != copyPlan.ID || len(p.Origins) != 2 || len(p.Views) != 4 || p.View.Read.Length != 4272 || p.View.ID != "grant/target" {
		t.Fatal(p)
	}
	q.Storage.Views[0].Inputs[0] = "bad"
	if p.Request.Storage.Views[0].Inputs[0] != "left" {
		t.Fatal("caller mutated plan")
	}
	ctx := context.Background()
	stop := errors.New("stop")
	_, e := engine.Run(ctx, p, grant, false, func(event string) error {
		if event == "validated" {
			return stop
		}
		return nil
	})
	if !errors.Is(e, stop) {
		t.Fatal(e)
	}
	r, e := d.Resume(ctx, p, grant)
	if e != nil || r.Summary.Delivered != 1 || r.Summary.Status != "completed" {
		t.Fatal(e, r.Summary)
	}
	pieces := r.Candidates[0].Content
	if len(pieces) != 2 || pieces[0].SourceID != "left" || pieces[0].Physical != 83 || pieces[0].Length != 1907 || pieces[1].SourceID != "right" || pieces[1].Physical != 15 || pieces[1].Length != 2365 {
		t.Fatal(pieces)
	}
	if !bytes.Equal(read(t, target(p, r.Receipts[0].File)), b) {
		t.Fatal("bad cross-device payload")
	}
	after, e := d.Resume(ctx, p, grant)
	if e != nil || !reflect.DeepEqual(r.Receipts, after.Receipts) {
		t.Fatal("replay", e)
	}
	p.Request.Storage.Views[0].Inputs = []string{"right", "left"}
	if _, e = d.Resume(ctx, p, grant); e == nil {
		t.Fatal("member swap was accepted")
	}
}
func TestMissingPhysicalAndLogicalGaps(t *testing.T) {
	q, _ := splitRequest(t)
	q.AllowPartial = true
	q.Storage.Members[0].Gaps = []d.Span{{Offset: 15 + 50, Length: 10}}
	q.Gaps = []d.Span{{Offset: 600, Length: 200}}
	p, g := plan(t, q)
	r, e := d.Run(context.Background(), p, g)
	expect := []d.Span{{Offset: 600, Length: 200}, {Offset: 1957, Length: 10}}
	if e != nil || !reflect.DeepEqual(r.Summary.Gaps, expect) || r.Summary.Written != 4062 {
		t.Fatal(e, r.Summary)
	}
	q, b := splitRequest(t)
	q.Storage.Members = append(q.Storage.Members, d.MemberSpec{ID: "missing", MissingBytes: 512})
	q.Storage.Members[0].Read.Offset += 512
	q.Storage.Views[1].Inputs = []string{"left", "missing", "right"}
	q.AllowPartial = true
	p, g = plan(t, q)
	r, e = d.Run(context.Background(), p, g)
	if e != nil || r.Summary.Written != 3760 || r.Summary.Status != "partial" || len(r.Candidates) != 1 {
		t.Fatal(e, r.Summary)
	}
	pieces := r.Candidates[0].Content
	if len(pieces) != 3 || pieces[1].State != d.Missing || pieces[1].SourceID != "missing" || pieces[1].Offset != 1907 {
		t.Fatal(pieces)
	}
	for _, receipt := range r.Receipts {
		w := receipt.Logical
		if !bytes.Equal(read(t, target(p, receipt.File)), b[w.Offset:w.End()]) {
			t.Fatal(w)
		}
	}
}

func TestStorageIdentityAndIsolation(t *testing.T) {
	for _, kind := range []string{"alias", "hardlink", "duplicate", "symlink", "mixed", "output", "work", "missing", "invalid-read", "gap-outside", "unused", "bad-role", "wrong-chunk"} {
		q, _ := splitRequest(t)
		m := &q.Storage.Members[0]
		switch kind {
		case "alias":
			m.Path = q.Storage.Members[1].Path
		case "hardlink":
			path := m.Path + "-alias"
			if e := os.Link(q.Storage.Members[1].Path, path); e != nil {
				t.Fatal(e)
			}
			m.Path = path
		case "duplicate":
			m.ID = "left"
		case "symlink":
			path := m.Path + "-link"
			if e := os.Symlink(m.Path, path); e != nil {
				t.Fatal(e)
			}
			m.Path = path
		case "mixed":
			q.Source = m.Path
		case "output":
			q.Output = filepath.Dir(m.Path)
		case "work":
			q.Work = filepath.Dir(m.Path)
		case "missing":
			m.MissingBytes = 10
		case "invalid-read":
			m.Read.Length = 99999
		case "gap-outside":
			m.Gaps = []d.Span{{Length: 10}}
		case "unused":
			q.Storage.Target = "right"
		case "bad-role":
			m.Role = "../scratch"
		case "wrong-chunk":
			q.Storage.Views[1].Chunk = 512
		}
		if _, e := d.Plan(q); e == nil {
			t.Fatal(kind)
		}
	}
	q, _ := splitRequest(t)
	p, g := plan(t, q)
	path := p.Origins[1].Path
	_, e := engine.Run(context.Background(), p, g, false, func(at string) error {
		if at == "validated" {
			b := read(t, path)
			if e := os.Rename(path, path+"-old"); e != nil {
				return e
			}
			return os.WriteFile(path, b, 0400)
		}
		return nil
	})
	if !errors.Is(e, d.ErrIdentity) {
		t.Fatal(e)
	}
	if _, e = d.Resume(context.Background(), p, g); !errors.Is(e, d.ErrIdentity) {
		t.Fatal(e)
	}
	if files, _ := os.ReadDir(q.Output); len(files) != 0 {
		t.Fatal(files)
	}
}

func TestCombinedReadBudget(t *testing.T) {
	q, _ := splitRequest(t)
	q.Budget.ReadBytes = 3000
	p, g := plan(t, q)
	if _, e := d.Run(context.Background(), p, g); !errors.Is(e, d.ErrBudget) {
		t.Fatal("per-member budget amplification", e)
	}
	q, _ = splitRequest(t)
	q.Budget.ReadBytes = 4512
	p, g = plan(t, q)
	r, e := d.Run(context.Background(), p, g)
	if !errors.Is(e, d.ErrBudget) || r.Summary.ReadBytes != 4512 || r.Summary.Status != "budget_exhausted" {
		t.Fatal(e, r.Summary)
	}
	if _, e = d.Resume(context.Background(), p, g); !errors.Is(e, d.ErrBudget) {
		t.Fatal(e)
	}
}
