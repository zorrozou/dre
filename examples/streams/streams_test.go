package streams_test

import (
	"bytes"
	"compress/gzip"
	"errors"
	"testing"

	"github.com/zorrozou/dre/pkg/filecheck"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Assemble one file from two separate members. Its signature itself
// straddles the member boundary. Neither disk contains a valid whole file.
func TestLogicalStream(t *testing.T) {
	var buf bytes.Buffer
	z := gzip.NewWriter(&buf)
	if _, err := z.Write([]byte("logical file")); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	body := buf.Bytes()
	original := append([]byte("!"), body...)
	original = append(original, '!')
	var members []f.Member
	var runs []f.Run
	var offset int64
	for i, id := range []string{"second", "first"} {
		b := original[:3]
		if i == 1 {
			b = original[3:]
		}
		disk := append([]byte("outside"), b...)
		view, e := f.ReaderView(id, "source", bytes.NewReader(disk), int64(len(disk)), nil)
		if e != nil {
			t.Fatal(e)
		}
		members = append(members, f.Member{ID: id, Role: "data", Version: "source", Size: int64(len(disk)), View: view})
		runs = append(runs, f.Run{Span: f.Span{Offset: offset, Length: int64(len(b))}, State: f.Data, Member: id, Physical: 7})
		offset += int64(len(b))
	}
	vol, e := f.NewVolume("example", "snapshot", members)
	if e != nil {
		t.Fatal(e)
	}
	obj := f.Object{Key: f.Key{Volume: "example", Object: "7"}, Status: f.Live, Size: offset, Runs: runs}
	view, e := vol.MapObject("object", obj)
	if e != nil {
		t.Fatal(e)
	}
	opts := filecheck.Options{Formats: []string{"gzip", "lucene"}, MaxBytes: offset, MaxRecords: 1}
	report, e := filecheck.Scan(t.Context(), view, opts)
	if e != nil || len(report.Records) != 1 {
		t.Fatal(e, report)
	}
	h := report.Records[0]
	if h.Region != (f.Span{Offset: 1, Length: int64(len(body))}) || h.Driver != "gzip" || h.Grade != "verified" {
		t.Fatal(h)
	}

	// Marking a member unavailable must break the signature, not replace
	// bytes with zeros. This result grants no permission to export.
	members[1].View = nil
	missing, e := f.NewVolume("example", "incomplete", members)
	if e != nil {
		t.Fatal(e)
	}
	view, e = missing.MapObject("object", obj)
	if e != nil {
		t.Fatal(e)
	}
	report, e = filecheck.Scan(t.Context(), view, opts)
	if e != nil || len(report.Records) != 0 || len(report.Gaps) != 1 || report.Gaps[0].Offset != 3 {
		t.Fatal(e, report)
	}
	opts.MaxBytes--
	if _, e = filecheck.Scan(t.Context(), view, opts); !errors.Is(e, f.ErrBudget) {
		t.Fatal(e)
	}
}
