package engine_test

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/zorrozou/dre/internal/driver"
	"github.com/zorrozou/dre/internal/engine"
	"github.com/zorrozou/dre/internal/policy"
	"github.com/zorrozou/dre/internal/testkit"
	d "github.com/zorrozou/dre/pkg/dre"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type sameSource struct{}

func (sameSource) Spec() f.Spec { return f.Spec{Name: "linked", Version: "1"} }
func (sameSource) Probe(ctx context.Context, v f.Volume) (f.Probe, error) {
	return f.Probe{Matched: true, VolumeID: "image", BlockSize: 512}, nil
}
func (sameSource) Open(ctx context.Context, v f.Volume, p f.Probe) (f.Scanner, error) {
	return f.ScanFunc(func(ctx context.Context, c uint64, limit int) (f.Batch, error) {
		o := f.Object{Key: f.Key{Volume: "image", Object: "12", Generation: "3"}, Status: f.Deleted, Size: 4272,
			Links: []f.Link{{Proven: true, Path: "project/file", Visibility: f.Deleted, Reason: "test relationship"}},
			Runs:  []f.Run{{Span: f.Span{Length: 4272}, Member: "data", Physical: 31, State: f.Data}}}
		return f.Batch{Objects: []f.Object{o}, Done: true, Next: 1}, nil
	}), nil
}
func TestJointRecoveryInterruptions(t *testing.T) {
	reg, e := driver.New(sameSource{})
	if e != nil {
		t.Fatal(e)
	}
	original := testkit.Envelope(4272)
	data := append(make([]byte, 31), original...)
	ctx := context.Background()
	for _, point := range []string{"validated", "reserved", "writing", "intent", "published", "receipt", "done"} {
		for _, folder := range []string{"", "project"} {
			q := sample(t, data)
			q.Directory = folder
			q.Drivers = []string{"linked", "lucene"}
			q.Budget.WriteBytes = int64(len(original))
			p, e := policy.PlanWith(reg, q)
			if e != nil {
				t.Fatal(e)
			}
			g := d.Grant{PlanID: p.ID}
			stop := errors.New("interrupted")
			_, e = engine.RunWith(reg, ctx, p, g, false, func(event string) error {
				if event == point {
					return stop
				}
				return nil
			})
			if !errors.Is(e, stop) {
				t.Fatal(point, e)
			}
			r, e := engine.RunWith(reg, ctx, p, g, true, nil)
			if e != nil || len(r.Receipts) != 1 || r.Summary.Correlated != 1 || r.Summary.Written != 4272 ||
				(r.Summary.Coalesced == 1) != (folder == "") || r.Receipts[0].CandidateID != r.Candidates[1].ID ||
				!bytes.Equal(read(t, target(p, r.Receipts[0].File)), original) {
				t.Fatal(point, e, r.Summary)
			}
			if r.Candidates[0].Provenance != "unknown" || r.Candidates[1].Provenance != "linked" {
				t.Fatal("directory authority transferred")
			}
			again, e := engine.RunWith(reg, ctx, p, g, true, nil)
			if e != nil || !reflect.DeepEqual(r.Receipts, again.Receipts) || !reflect.DeepEqual(r.Candidates, again.Candidates) {
				t.Fatal(point, e)
			}
		}
	}
}
