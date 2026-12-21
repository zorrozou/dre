package engine_test

import (
	"context"
	"errors"
	"testing"

	"github.com/zorrozou/dre/internal/driver"
	"github.com/zorrozou/dre/internal/engine"
	"github.com/zorrozou/dre/internal/policy"
	d "github.com/zorrozou/dre/pkg/dre"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type locatorFS struct{ overrun bool }

func (locatorFS) Spec() f.Spec            { return f.Spec{Name: "search", Version: "1"} }
func (locatorFS) Anchor() ([]byte, int64) { return []byte("VOLA"), 3 }
func (l locatorFS) Locate(ctx context.Context, v f.Volume) (int64, error) {
	m, e := v.Single()
	if e != nil {
		return 0, e
	}
	if l.overrun {
		return m.Size + 1, nil
	}
	return 20, nil
}
func (locatorFS) Probe(ctx context.Context, v f.Volume) (f.Probe, error) {
	m, e := v.Single()
	if e != nil || m.Size != 20 {
		return f.Probe{}, f.ErrRange
	}
	b, ok, e := f.Exact(ctx, m.View, 19, 1)
	return f.Probe{VolumeID: "v", Matched: ok && b[0] == '!', BlockSize: 1}, e
}
func (locatorFS) Open(context.Context, f.Volume, f.Probe) (f.Scanner, error) {
	panic("inventory started recovery")
}

func TestLocateResume(t *testing.T) {
	const boundary = 4 << 20
	data := make([]byte, boundary+2048)
	for _, offset := range []int{10, boundary - 4, boundary + 1000} {
		copy(data[offset+3:], "VOLA")
		data[offset+19] = '!'
	}
	copy(data[200:], "VOLA")
	q := sample(t, data)
	q.FindVolumes = true
	q.Window = 65537
	reg, e := driver.New(locatorFS{})
	if e != nil {
		t.Fatal(e)
	}
	p, e := policy.PlanWith(reg, q)
	if e != nil {
		t.Fatal(e)
	}
	g := d.Grant{PlanID: p.ID}
	ctx := context.Background()
	stop := errors.New("pause")
	r, e := engine.RunWith(reg, ctx, p, g, false, func(ev string) error {
		if ev == "volume-batch" {
			return stop
		}
		return nil
	})
	if !errors.Is(e, stop) || r.Summary.Scanned != boundary || r.Summary.Volumes != 2 {
		t.Fatal(r, e)
	}
	r, e = engine.RunWith(reg, ctx, p, g, true, nil)
	if e != nil || r.Summary.Volumes != 3 || r.Summary.Unscanned != 0 || r.Summary.Candidates != 0 || len(r.Receipts) != 0 {
		t.Fatal(r, e)
	}
	for i, want := range []int64{10, boundary - 4, boundary + 1000} {
		if r.Volumes[i].Span != (d.Span{Offset: want, Length: 20}) {
			t.Fatal(r.Volumes)
		}
	}
	p.Anchors[0].Offset++
	if _, e = engine.RunWith(reg, ctx, p, g, true, nil); e == nil {
		t.Fatal("grant accepted a new offset")
	}
}
func TestLocateRejectsOversize(t *testing.T) {
	q := sample(t, []byte("___VOLA____________________________"))
	q.FindVolumes = true
	reg, e := driver.New(locatorFS{overrun: true})
	if e != nil {
		t.Fatal(e)
	}
	p, e := policy.PlanWith(reg, q)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = engine.RunWith(reg, context.Background(), p, d.Grant{PlanID: p.ID}, false, nil); !errors.Is(e, f.ErrRange) {
		t.Fatal(e)
	}
	q.Drivers = []string{"lucene"}
	if _, e = policy.PlanWith(reg, q); e == nil {
		t.Fatal("carving silently enabled")
	}
	q.Drivers = []string{"ext4"}
	if _, e = policy.PlanWith(reg, q); e == nil {
		t.Fatal("unavailable driver enabled")
	}
}
