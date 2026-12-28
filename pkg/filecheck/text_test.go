package filecheck_test

import (
	"bytes"
	"testing"

	fc "github.com/zorrozou/dre/pkg/filecheck"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestTextOptionsAndMissing(t *testing.T) {
	b := []byte("{\"window\":12,\"height\":10,\"count\":35}\n")
	n := int64(len(b))
	v, e := f.ReaderView("data", "one", bytes.NewReader(b), n, nil)
	if e != nil {
		t.Fatal(e)
	}
	opts := fc.Options{Formats: []string{"text"}, MaxBytes: n, TextBlockSize: 512}
	got, e := fc.Scan(t.Context(), v, opts)
	if e != nil || len(got.Records) != 1 || got.Records[0].Grade != "partial" || got.Records[0].Codec != "json" || got.Records[0].Readable != n {
		t.Fatal(got, e)
	}
	got, e = fc.Scan(t.Context(), altered{v, "inferred"}, opts)
	if e != nil || len(got.Records) != 0 || len(got.Gaps) != 1 || got.Gaps[0] != got.Range {
		t.Fatal(got, e)
	}
	opts.TextMinScore = 99
	if r, e := fc.Scan(t.Context(), v, opts); e != nil || len(r.Records) != 0 {
		t.Fatal(r, e)
	}
	opts.TextMinScore = 101
	if _, e := fc.Scan(t.Context(), v, opts); e == nil {
		t.Fatal("invalid minimum")
	}
	opts.TextMinScore = 0
	opts.Formats = []string{"lucene"}
	if _, e := fc.Scan(t.Context(), v, opts); e == nil {
		t.Fatal("unbound width")
	}
}
