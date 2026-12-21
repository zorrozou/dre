// Package prepared demonstrates transient discovery in a third-party driver.
// A complete survey must identify a unique header. A normal first open can
// revisit that location. Open alone must also work after a process restart.
package prepared_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/zorrozou/dre/pkg/dre"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	ft "github.com/zorrozou/dre/pkg/fsdrivertest"
)

type records struct{ surveys, starts atomic.Int64 }

var _ f.PreparedDriver = (*records)(nil)

func (*records) Spec() f.Spec { return f.Spec{Name: "selfpage", Version: "1"} }

func (d *records) discover(ctx context.Context, v f.Volume) (f.Probe, int64, error) {
	if err := ctx.Err(); err != nil {
		return f.Probe{}, 0, err
	}
	d.surveys.Add(1)
	m, e := v.Single()
	if e != nil {
		return f.Probe{}, 0, e
	}
	var p f.Probe
	var offset int64
	_, e = f.WalkPages(ctx, m.View, f.Span{Length: m.Size}, f.PagePlan{Sizes: []int64{512}, Marker: []byte("SELF"), MaxHits: 8}, func(x f.PageCandidate) error {
		if p.Matched {
			return f.ErrCorrupt
		}
		hash := sha256.Sum256(x.Bytes)
		p = f.Probe{Matched: true, BlockSize: 512, VolumeID: hex.EncodeToString(hash[:]), Reason: "one complete SELF page"}
		offset = x.Offset
		return nil
	})
	return p, offset, e
}
func (d *records) Probe(ctx context.Context, v f.Volume) (f.Probe, error) {
	p, _, e := d.discover(ctx, v)
	return p, e
}
func (d *records) Open(ctx context.Context, v f.Volume, p f.Probe) (f.Scanner, error) {
	fresh, at, e := d.discover(ctx, v)
	if e != nil {
		return nil, e
	}
	if fresh != p || !p.Matched {
		return nil, f.ErrCorrupt
	}
	return openAt(ctx, v, p, at)
}
func (d *records) Prepare(ctx context.Context, v f.Volume) (f.Probe, f.StartScanner, error) {
	p, at, e := d.discover(ctx, v)
	if e != nil || !p.Matched {
		return p, nil, e
	}
	return p, func(ctx context.Context) (f.Scanner, error) {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		d.starts.Add(1)
		return openAt(ctx, v, p, at)
	}, nil
}

func openAt(ctx context.Context, v f.Volume, p f.Probe, at int64) (f.Scanner, error) {
	m, e := v.Single()
	if e != nil {
		return nil, e
	}
	b, ok, e := f.Exact(ctx, m.View, at, 512)
	if e != nil {
		return nil, e
	}
	hash := sha256.Sum256(b)
	if !ok || hex.EncodeToString(hash[:]) != p.VolumeID {
		return nil, f.ErrCorrupt
	}
	return f.ScanFunc(func(ctx context.Context, cursor uint64, limit int) (f.Batch, error) {
		if e := ctx.Err(); e != nil {
			return f.Batch{}, e
		}
		if limit <= 0 || cursor > 1 {
			return f.Batch{}, f.ErrRange
		}
		batch := f.Batch{Next: 1, Done: true}
		if cursor == 0 {
			batch.Objects = []f.Object{{Key: f.Key{Volume: p.VolumeID, Object: "body", Generation: "1"}, Status: f.Live, Size: 4,
				Runs: []f.Run{{Span: f.Span{Length: 4}, State: f.Data, Member: m.ID, Physical: at + 4}}}}
		}
		return batch, nil
	}), nil
}

func input(t *testing.T, raw []byte) f.Volume {
	t.Helper()
	r, e := f.ReaderView("disk", "one", bytes.NewReader(raw), int64(len(raw)), nil)
	if e != nil {
		t.Fatal(e)
	}
	v, e := f.NewVolume("volume", "one", []f.Member{{ID: "data", Role: "data", Version: "one", View: r, Size: int64(len(raw))}})
	if e != nil {
		t.Fatal(e)
	}
	return v
}

func TestPreparedContract(t *testing.T) {
	src := make([]byte, 8192)
	copy(src[1024:], "SELFdata")
	v := input(t, src)
	d := new(records)
	report, e := ft.Check(t.Context(), d, v, ft.Options{})
	if e != nil || report.Objects != 1 || d.starts.Load() != 1 {
		t.Fatal(report, e, d.starts.Load())
	}
	p, start, e := d.Prepare(t.Context(), v)
	if e != nil || start == nil {
		t.Fatal(e)
	}
	src[1028] ^= 1
	if _, e = start(t.Context()); !errors.Is(e, f.ErrCorrupt) {
		t.Fatal("changed page", e)
	}
	if _, e = d.Open(t.Context(), v, p); !errors.Is(e, f.ErrCorrupt) {
		t.Fatal("changed identity", e)
	}
	if _, e = ft.Check(t.Context(), d, input(t, make([]byte, 512)), ft.Options{Expect: ft.NotMatched}); e != nil {
		t.Fatal(e)
	}
}

func TestOneSurveyPerFreshRun(t *testing.T) {
	d := new(records)
	engine, e := dre.New(d)
	if e != nil {
		t.Fatal(e)
	}
	const jobs = 16
	for n := 0; n < jobs; n++ {
		t.Run(string(rune('a'+n)), func(t *testing.T) {
			t.Parallel()
			raw := make([]byte, 512*jobs)
			copy(raw[n*512:], "SELFdata")
			raw[n*512+7] = byte(n)
			file := filepath.Join(t.TempDir(), "disk")
			if e := os.WriteFile(file, raw, 0400); e != nil {
				t.Fatal(e)
			}
			p, e := engine.Plan(dre.Request{Work: t.TempDir(), Output: t.TempDir(), Source: file, IncludeLive: true, Drivers: []string{"selfpage"}})
			if e != nil {
				t.Fatal(e)
			}
			r, e := engine.Run(t.Context(), p, dre.Grant{PlanID: p.ID})
			if e != nil || len(r.Receipts) != 1 {
				t.Fatal(e, r.Summary)
			}
			want := sha256.Sum256(raw[n*512+4 : n*512+8])
			if r.Receipts[0].SHA256 != hex.EncodeToString(want[:]) {
				t.Fatal("wrong offset", n)
			}
		})
	}
	t.Cleanup(func() {
		if d.surveys.Load() != jobs || d.starts.Load() != jobs {
			t.Errorf("surveys=%d starts=%d", d.surveys.Load(), d.starts.Load())
		}
	})
}
