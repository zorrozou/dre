// Package targeted demonstrates a historical driver which accepts only
// an independently identified object. Even if a driver suggests the wrong
// bytes, the engine must not deliver them based on identity alone.
package targeted_test

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zorrozou/dre/pkg/dre"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type toy struct{ file f.ExpectedFile }

var _ f.Targeted = toy{}

func (toy) Spec() f.Spec { return f.Spec{Name: "replica", Version: "1"} }
func (d toy) WithExpectedFile(file f.ExpectedFile) (f.Driver, error) {
	if file.Size > 512 {
		return nil, f.ErrRange
	}
	d.file = file
	return d, nil
}
func (d toy) Probe(ctx context.Context, v f.Volume) (f.Probe, error) {
	m, e := v.Single()
	if e != nil {
		return f.Probe{}, e
	}
	b, ok, e := f.Exact(ctx, m.View, 0, 4)
	return f.Probe{Matched: ok && string(b) == "COPY", VolumeID: "test", BlockSize: 512}, e
}
func (d toy) Open(ctx context.Context, v f.Volume, p f.Probe) (f.Scanner, error) {
	if d.file.Object != "record" || d.file.Generation != "2" || d.file.Size != 5 {
		return f.ObjectList{}, nil
	}
	m, e := v.Single()
	if e != nil {
		return nil, e
	}
	for _, off := range []int64{512, 1024} {
		b, ok, e := f.Exact(ctx, m.View, off, d.file.Size)
		if e != nil {
			return nil, e
		}
		if !ok || fmt.Sprintf("%x", sha256.Sum256(b)) != d.file.SHA256 {
			continue
		}
		obj := f.Object{Status: f.Historical, Key: f.Key{Volume: p.VolumeID, Object: "record", Generation: "2"}, Size: 5, RequireDigest: true,
			Runs: []f.Run{{Span: f.Span{Length: 5}, Member: m.ID, Physical: off, State: f.Data, Reason: "candidate replica"}}}
		return f.ObjectList{Objects: []f.Object{obj}}, nil
	}
	return f.ObjectList{}, nil
}

func TestSelectReplica(t *testing.T) {
	engine, e := dre.New(toy{})
	if e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(t.TempDir(), "input")
	data := make([]byte, 1536)
	copy(data, "COPY")
	copy(data[512:], "early")
	copy(data[1024:], "later")
	if e = os.WriteFile(path, data, 0400); e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		gen, body string
		match     bool
	}{
		{"2", "later", true}, {"2", "early", true}, {"1", "early", false}, {"2", "other", false},
	} {
		t.Run(tc.gen+tc.body, func(t *testing.T) {
			t.Parallel()
			sum := fmt.Sprintf("%X", sha256.Sum256([]byte(tc.body)))
			target := &dre.ExpectedFile{Object: "record", Generation: tc.gen, Size: 5, SHA256: sum}
			q := dre.Request{Source: path, Work: t.TempDir(), Output: t.TempDir(), Drivers: []string{"replica"}, ExpectedFile: target}
			p, e := engine.Plan(q)
			if e != nil {
				t.Fatal(e)
			}
			// A plan owns a normalized copy, independent of the caller.
			target.Generation = "changed"
			if p.Request.ExpectedFile.Generation != tc.gen || p.Request.ExpectedFile.SHA256 != strings.ToLower(sum) {
				t.Fatal(p.Request.ExpectedFile)
			}
			g := dre.Grant{PlanID: p.ID}
			r, e := engine.Run(t.Context(), p, g)
			if e != nil || len(r.Receipts) > 1 || (len(r.Receipts) == 1) != tc.match {
				t.Fatal(e, r.Summary)
			}
			if tc.match {
				got, e := os.ReadFile(filepath.Join(q.Output, "job-"+p.ID, r.Receipts[0].File))
				if e != nil || string(got) != tc.body {
					t.Fatal(e, string(got))
				}
			}
			if _, e = engine.Resume(t.Context(), p, g); e != nil {
				t.Fatal(e)
			}
			p.Request.ExpectedFile.Generation = "3"
			if _, e = engine.Resume(t.Context(), p, g); e == nil {
				t.Fatal("changed generation accepted")
			}
		})
	}
}
