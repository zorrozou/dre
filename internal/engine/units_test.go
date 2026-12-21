package engine_test

import (
	"bytes"
	"compress/zlib"
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/zorrozou/dre/internal/driver"
	"github.com/zorrozou/dre/internal/engine"
	"github.com/zorrozou/dre/internal/policy"
	d "github.com/zorrozou/dre/pkg/dre"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type unitFS struct{ one, two f.Unit }

func (unitFS) Spec() f.Spec { return f.Spec{Name: "test-units", Version: "1"} }
func (unitFS) Probe(context.Context, f.Volume) (f.Probe, error) {
	return f.Probe{Matched: true, VolumeID: "u", Reason: "test"}, nil
}
func (u unitFS) Open(ctx context.Context, v f.Volume, p f.Probe) (f.Scanner, error) {
	return f.ScanFunc(func(ctx context.Context, cursor uint64, limit int) (f.Batch, error) {
		a, b := u.one.DecodedSize-u.one.Skip, u.two.DecodedSize-u.two.Skip
		o := f.Object{Key: f.Key{Volume: "u", Object: "1"}, Size: 4 + a + b, Status: f.Historical, Runs: []f.Run{
			{Span: f.Span{Length: 2}, State: f.Data, Member: "data", Physical: 0},
			{Span: f.Span{Offset: 2, Length: a}, State: f.Decoded, Unit: &u.one},
			{Span: f.Span{Offset: 2 + a, Length: b}, State: f.Decoded, Unit: &u.two},
			{Span: f.Span{Offset: 2 + a + b, Length: 2}, State: f.Data, Member: "data", Physical: 2},
		}}
		return f.Batch{Objects: []f.Object{o}, Done: true, Next: 1}, nil
	}), nil
}

func TestDecodeAndResume(t *testing.T) {
	pack := func(payload []byte) []byte {
		var b bytes.Buffer
		w := zlib.NewWriter(&b)
		if _, e := w.Write(payload); e != nil {
			t.Fatal(e)
		}
		if e := w.Close(); e != nil {
			t.Fatal(e)
		}
		return b.Bytes()
	}
	a := bytes.Repeat([]byte("first section"), 1193)
	b := bytes.Repeat([]byte("another"), 789)
	for _, mode := range []string{"ok", "missing", "wrong-checksum", "wrong-size", "nonzero-pad", "no-partial", "limit"} {
		t.Run(mode, func(t *testing.T) {
			first, second := pack(a), pack(b)
			secondLength := len(second)
			second = append(second, make([]byte, 4096-len(second))...)
			switch mode {
			case "wrong-checksum":
				second[secondLength-1] ^= 255
			case "nonzero-pad":
				second[len(second)-1] = 1
			}
			src := append([]byte("[{}]"), first...)
			at := int64(len(src))
			src = append(src, second...)
			one, two := f.Unit{Codec: "zlib", Skip: 19, DecodedSize: int64(len(a)), Inputs: []f.EncodedRange{{Member: "data", Physical: 4, Length: int64(len(first))}}},
				f.Unit{Codec: "zlib", Align: 4096, DecodedSize: int64(len(b)), Inputs: []f.EncodedRange{{Member: "data", Physical: at, Length: int64(len(second))}}}
			if mode == "wrong-size" {
				two.DecodedSize--
			}
			q := sample(t, src)
			q.AllowPartial = mode != "no-partial"
			q.Drivers = []string{"test-units"}
			if mode == "no-partial" || mode == "missing" {
				q.Gaps = []d.Span{{Offset: at + 3, Length: 1}}
			}
			if mode == "limit" {
				q.MaxExpanded = int64(len(a) + len(b) - 1)
			}
			reg, e := driver.New(unitFS{one, two})
			if e != nil {
				t.Fatal(e)
			}
			p, e := policy.PlanWith(reg, q)
			if e != nil {
				t.Fatal(e)
			}
			stop := errors.New("interrupt")
			auth := d.Grant{PlanID: p.ID}
			r, e := engine.RunWith(reg, t.Context(), p, auth, false, func(step string) error {
				if step == "filesystem-batch" {
					return stop
				}
				return nil
			})
			if !errors.Is(e, stop) || len(r.Candidates) != 1 || len(r.Receipts) != 0 {
				t.Fatal(r.Summary, e)
			}
			done, e := engine.RunWith(reg, t.Context(), p, auth, true, nil)
			if e != nil || len(done.Candidates) != 1 {
				t.Fatal(e)
			}
			x := done.Candidates[0]
			var outputs [][]byte
			for _, rec := range done.Receipts {
				outputs = append(outputs, read(t, target(p, rec.File)))
			}
			if mode == "limit" {
				if x.Grade != "unverified" || len(outputs) != 0 {
					t.Fatal("expanded count bypass", x)
				}
				return
			}
			if len(x.Content) != 4 || x.Content[1].State != f.Decoded || x.Content[1].Decoding.OutputOffset != 19 || x.Content[1].Decoding.Inputs[0].Physical != 4 {
				t.Fatal(x.Content)
			}
			var wanted [][]byte
			switch mode {
			case "ok":
				wanted = [][]byte{bytes.Join([][]byte{src[:2], a[19:], b, src[2:4]}, nil)}
				if x.Grade != "mapped" || x.Content[2].Decoding.Padding != int64(4096-secondLength) {
					t.Fatal(x.Grade)
				}
			case "no-partial":
				if x.Disposition != "withheld" {
					t.Fatal(x)
				}
			default:
				wanted = [][]byte{src[:2], a[19:], src[2:4]}
				if x.Grade != "partial" || x.Content[2].State != f.Missing || x.Content[2].Decoding.OutputSHA256 != "" {
					t.Fatal(x.Grade)
				}
				if mode == "missing" && len(x.Content[2].Decoding.Inputs) != 3 {
					t.Fatal("gap not preserved")
				}
			}
			if !reflect.DeepEqual(outputs, wanted) {
				t.Fatal("wrong restored bytes", mode, len(outputs))
			}
			again, e := engine.RunWith(reg, t.Context(), p, auth, true, nil)
			if e != nil || !reflect.DeepEqual(done.Candidates, again.Candidates) || !reflect.DeepEqual(done.Receipts, again.Receipts) {
				t.Fatal("changed on replay", e)
			}
		})
	}
}
