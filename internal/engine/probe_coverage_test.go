package engine_test

import (
	"context"
	"reflect"
	"strings"
	"sync"
	"testing"

	d "github.com/zorrozou/dre/pkg/dre"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type observingFS struct{ alternate bool }

func (observingFS) Spec() f.Spec { return f.Spec{Name: "observe", Version: "1"} }
func (drv observingFS) Probe(ctx context.Context, v f.Volume) (f.Probe, error) {
	member, err := v.Single()
	if err != nil {
		return f.Probe{}, err
	}
	// Read two locations concurrently, never touching the rest of the view.
	var wg sync.WaitGroup
	var errs [2]error
	for i, at := range []int64{6, 2} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, errs[i] = f.Exact(ctx, member.View, at, 2)
		}()
	}
	wg.Wait()
	for _, e := range errs {
		if e != nil {
			return f.Probe{}, e
		}
	}
	if drv.alternate {
		_, ok, e := f.Exact(ctx, member.View, 0, 1)
		if e != nil || !ok {
			return f.Probe{}, f.ErrGap
		}
		return f.Probe{Matched: true, VolumeID: "mirror", Reason: "alternate header"}, nil
	}
	return f.Probe{Reason: "not identified"}, nil
}
func (observingFS) Open(context.Context, f.Volume, f.Probe) (f.Scanner, error) {
	return f.ObjectList{}, nil
}

func TestProbeCoverage(t *testing.T) {
	for _, tc := range []struct {
		name      string
		gaps      []f.Span
		alternate bool
		want      bool
		bytes     int64
	}{
		{"clean", nil, false, false, 4},
		{"outside", []f.Span{{Offset: 4, Length: 1}}, false, false, 4},
		{"inside", []f.Span{{Offset: 3, Length: 1}, {Offset: 6, Length: 1}}, false, true, 1},
		{"alternate", []f.Span{{Offset: 3, Length: 1}}, true, false, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, err := d.New(observingFS{alternate: tc.alternate})
			if err != nil {
				t.Fatal(err)
			}
			q := sample(t, []byte("0123456789"))
			q.ListOnly, q.Output = true, ""
			q.Drivers = []string{"observe"}
			q.Gaps = tc.gaps
			p, err := e.Plan(q)
			if err != nil {
				t.Fatal(err)
			}
			g := d.Grant{PlanID: p.ID}
			r, err := e.Run(t.Context(), p, g)
			if err != nil || len(r.Filesystems) != 1 || len(r.Receipts) != 0 || r.Summary.ReadBytes != tc.bytes {
				t.Fatal(err, r.Summary)
			}
			progress := r.Filesystems[0]
			if tc.want {
				if progress.Status != "not_matched" || r.Summary.Status != "partial" || len(progress.Issues) != 1 ||
					progress.Issues[0].Check != "filesystem probe coverage" || !strings.Contains(progress.Issues[0].Reason, "data at [3,4)") {
					t.Fatal(progress, r.Summary)
				}
			} else if len(progress.Issues) != 0 || progress.Probe.Matched != tc.alternate {
				t.Fatal(progress)
			}
			// Saving an index also fingerprints all readable source bytes.
			q.SaveIndex = true
			p, err = e.Plan(q)
			if err != nil {
				t.Fatal(err)
			}
			g = d.Grant{PlanID: p.ID}
			fast := r.Filesystems
			r, err = e.Run(t.Context(), p, g)
			expected := tc.bytes + 10
			for _, gap := range tc.gaps {
				expected -= gap.Length
			}
			if err != nil || r.Summary.ReadBytes != expected || !reflect.DeepEqual(r.Filesystems, fast) {
				t.Fatal(err, r.Summary)
			}
			after, err := e.Resume(t.Context(), p, g)
			if err != nil || !reflect.DeepEqual(after.Filesystems, r.Filesystems) || r.Summary.IndexID == "" || after.Summary.IndexID != r.Summary.IndexID {
				t.Fatal(err, after.Filesystems)
			}
		})
	}
}
