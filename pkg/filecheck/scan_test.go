package filecheck_test

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/zorrozou/dre/internal/content"
	"github.com/zorrozou/dre/internal/testkit"
	fc "github.com/zorrozou/dre/pkg/filecheck"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type altered struct {
	f.View
	change string
}

func (v altered) Read(ctx context.Context, w f.Span, emit func(f.Piece) error) error {
	if v.change == "skip" {
		return nil
	}
	return v.View.Read(ctx, w, func(p f.Piece) error {
		switch v.change {
		case "offset":
			p.Offset++
		case "length":
			p.Bytes = p.Bytes[:len(p.Bytes)-1]
		case "flag":
			p.State = f.Rebuilt
		case "unknown":
			p.State = f.State("absent")
		case "decoded":
			p.State = f.Decoded
		case "guard":
			p.State = f.Zero
		case "false":
			p.State = f.Missing
		case "inferred":
			p.State = f.Inferred
		}
		return emit(p)
	})
}

func TestInvalidViewsAndCaps(t *testing.T) {
	body := testkit.Envelope(256)
	view, e := f.ReaderView("data", "one", bytes.NewReader(body), 256, nil)
	if e != nil {
		t.Fatal(e)
	}
	opts := fc.Options{Formats: []string{"lucene"}}
	for _, which := range []string{"skip", "offset", "length", "flag", "unknown", "decoded", "guard", "false"} {
		got, e := fc.Scan(t.Context(), altered{view, which}, opts)
		if !errors.Is(e, f.ErrCorrupt) || !reflect.DeepEqual(got, fc.Report{}) {
			t.Fatal(which, got, e)
		}
	}
	got, e := fc.Scan(t.Context(), altered{view, "inferred"}, opts)
	if e != nil || len(got.Records) > 0 || len(got.Gaps) != 1 || got.Gaps[0] != got.Range {
		t.Fatal(got, e)
	}
	for _, bad := range []fc.Options{{}, {Formats: []string{"ext4"}}, {Formats: []string{"lucene", "lucene"}},
		{Formats: opts.Formats, MaxRecords: 100001}, {Formats: opts.Formats, MaxBytes: -1}, {Formats: opts.Formats, MaxExpanded: -1}} {
		if _, e := fc.Scan(t.Context(), view, bad); e == nil {
			t.Fatal(bad)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := fc.Scan(ctx, view, opts); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	for _, n := range []int{2, 3, 128} {
		b := bytes.Repeat(body, n)
		v, err := f.ReaderView("data", "one", bytes.NewReader(b), int64(len(b)), nil)
		if err != nil {
			t.Fatal(err)
		}
		opts.MaxRecords = 1
		if r, e := fc.Scan(t.Context(), v, opts); !errors.Is(e, f.ErrBudget) || !reflect.DeepEqual(r, fc.Report{}) {
			t.Fatal(r, e)
		}
	}
}

func TestBoundedAndAmbiguous(t *testing.T) {
	body := testkit.Envelope(512)
	testkit.Seal(body[:144])
	testkit.Seal(body)
	image := append(testkit.Envelope(160), body...)
	image = append(image, testkit.Envelope(128)...)
	for _, gaps := range [][]f.Span{nil, {{Offset: 160 + 90, Length: 4}}} {
		w := f.Span{Offset: 160, Length: 512}
		v, e := content.NewSource(bytes.NewReader(image), "case", f.Descriptor{ID: "case", Read: w}, gaps, 1, 0)
		if e != nil {
			t.Fatal(e)
		}
		got, e := fc.Scan(t.Context(), v, fc.Options{Formats: []string{"lucene"}})
		if e != nil || got.Range != w || len(got.Records) != 2 || !reflect.DeepEqual(got.Gaps, gaps) {
			t.Fatal(got, e)
		}
		for i, rec := range got.Records {
			if rec.Grade != "ambiguous" || rec.Region.Offset != w.Offset || rec.Region.Length != []int64{144, 512}[i] {
				t.Fatal(rec)
			}
			lost := int64(0)
			if gaps != nil {
				lost = 4
			}
			if rec.Readable != rec.Region.Length-lost {
				t.Fatal(rec)
			}
		}
	}
}
