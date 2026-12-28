package catalog

import (
	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/names"
	"testing"
)

func TestPortableLinks(t *testing.T) {
	confirmed := func(s string) c.Link { return c.Link{Path: s, Proven: true, Visibility: f.Visible, Reason: "observed"} }
	key := c.FileKey{Object: "12", Volume: "v1", Stream: "more"}
	obj := c.Object{Status: f.Live, Key: key, Size: 6}
	x := c.Candidate{Driver: "ntfs", ID: FileID("ntfs", key), File: &obj, Grade: "mapped", Disposition: "mapped", Readable: 6}
	q := c.Request{IncludeLive: true, PortableNames: true}
	check := func(s string) {
		t.Helper()
		want := x.ID + ".bin"
		if s != "" {
			want = "DRE-" + s + "-stream-more+" + want
		}
		if got := WholeName(q, &x); got != want {
			t.Fatalf("got %q want %q", got, want)
		}
	}
	check("")
	hidden, stale, encoded, old := confirmed("aa/a"), confirmed("aa/b"), confirmed("aa/c"), confirmed("bb/old")
	hidden.Visibility = "hidden"
	stale.Proven = false
	encoded.Original = names.Original{Encoding: names.Bytes, Hex: "6364"}
	old.Visibility = f.Deleted
	obj.Links = []c.Link{hidden, stale, encoded, confirmed("../../x"), confirmed("bbplus/no"), confirmed("cc/new"), old}
	check("old")
	obj.Links[4], obj.Links[6] = obj.Links[6], obj.Links[4]
	check("old")
	q.Directory = "aa"
	check("")
	q.Directory = "cc"
	check("new")
	q.IncludeLive = false
	check("")
	q.IncludeLive = true
	q.PortableNames = false
	check("")
	q.PortableNames = true
	obj.Fragment = &c.Span{Length: 6}
	check("")
	obj.Fragment = nil
	obj.Unresolved = "conflict"
	check("")
	obj.Unresolved = ""
	x.AssumedZero = 1
	check("")
	x.AssumedZero = 0
	x.Grade = "partial"
	check("")
	x.Grade = "mapped"
	x.Readable = 5
	check("")
	x.Readable = 6
	check("new")
}
