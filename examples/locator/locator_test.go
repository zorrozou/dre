package locator_test

import (
	"bytes"
	"context"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	ft "github.com/zorrozou/dre/pkg/fsdrivertest"
)

// Toy layout: a two-byte magic at offset 2, a length and a final marker.
// This example only exercises volume discovery, never inventory.
type demo struct{}

func (demo) Spec() f.Spec            { return f.Spec{Name: "locdemo", Version: "1"} }
func (demo) Anchor() ([]byte, int64) { return []byte("DR"), 2 }
func (demo) Locate(ctx context.Context, v f.Volume) (int64, error) {
	if e := ctx.Err(); e != nil {
		return 0, e
	}
	m, e := v.Single()
	if e != nil || m.Size < 6 {
		return 0, e
	}
	h, ok, e := f.Exact(ctx, m.View, 2, 3)
	if e != nil || !ok || string(h[:2]) != "DR" || h[2] < 6 || int64(h[2]) > m.Size {
		return 0, e
	}
	return int64(h[2]), nil
}
func (d demo) Probe(ctx context.Context, v f.Volume) (f.Probe, error) {
	n, e := d.Locate(ctx, v)
	if n == 0 || e != nil {
		return f.Probe{}, e
	}
	m, _ := v.Single()
	b, ok, e := f.Exact(ctx, m.View, n-1, 1)
	if e != nil || !ok || b[0] != '!' || n != m.Size {
		return f.Probe{}, e
	}
	return f.Probe{Matched: true, VolumeID: "sample", BlockSize: 1}, nil
}
func (demo) Open(context.Context, f.Volume, f.Probe) (f.Scanner, error) {
	panic("locating a volume must not enumerate files")
}
func TestLocation(t *testing.T) {
	var driver f.LocatingDriver = demo{}
	for _, tc := range []struct {
		fixture string
		length  int64
		hit     bool
	}{
		{"prefix..DR\x08ab!suffix", 8, true},
		{"prefix..DR\x08ab?suffix", 0, true},
		{"prefix..XY\x08ab!suffix", 0, false},
	} {
		v, e := f.ReaderView("fixture", "immutable", bytes.NewReader([]byte(tc.fixture)), int64(len(tc.fixture)), nil)
		if e != nil {
			t.Fatal(e)
		}
		out, e := ft.CheckLocator(t.Context(), driver, v, f.Span{Offset: 6, Length: tc.length}, 128)
		if e != nil || out.AnchorHit != tc.hit || out.Span.Length != tc.length {
			t.Fatal(out, e)
		}
	}
}
