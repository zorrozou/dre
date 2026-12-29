package catalog

import (
	"bytes"
	"encoding/json"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestFormerNameNeverAuthorizesDirectory(t *testing.T) {
	p := c.Probe{VolumeID: "volume"}
	link := f.Link{Path: "dir/sample", Visibility: f.Deleted, Parent: "82", Reason: "observed change"}
	original, e := json.Marshal(link)
	if e != nil || bytes.Contains(original, []byte("name_change")) {
		t.Fatal("unexpected empty event")
	}
	q := c.Request{Directory: "dir", IncludeLive: true}
	o := c.Object{Key: f.Key{Volume: p.VolumeID, Object: "99"}, Status: f.Deleted}
	start := uint64(1<<63) + 7
	for _, k := range []string{f.NameReassigned, f.AliasRemoved, f.LastUnlink} {
		link.Change = f.NameChange{Kind: k, Timeline: "sample", Observed: start, Changed: start + 1}
		encoded, err := json.Marshal(link)
		var decoded f.Link
		if err != nil || !bytes.Contains(encoded, []byte(`"observed":"9223372036854775815"`)) || json.Unmarshal(encoded, &decoded) != nil || decoded != link {
			t.Fatalf("inexact name change: %s", encoded)
		}
		o.Links = []f.Link{decoded}
		if validateObject(o, p) != nil || Allowed(q, o) || Confirmed(decoded) {
			t.Fatal("old name as grant")
		}
	}
	for i, mutate := range []func(*f.Link){
		func(l *f.Link) { l.Proven = true }, func(l *f.Link) { l.Visibility = f.Visible },
		func(l *f.Link) { l.Change.Changed = l.Change.Observed }, func(l *f.Link) { l.Change.Observed++ },
		func(l *f.Link) { l.Change.Observed = 0 }, func(l *f.Link) { l.Change.Timeline = "" },
		func(l *f.Link) { l.Change.Kind = "renamed" }, func(l *f.Link) { l.Parent = "" }, func(l *f.Link) { l.Reason = "" },
	} {
		v := link
		mutate(&v)
		o.Links = []f.Link{v}
		if validateObject(o, p) == nil || Allowed(q, o) || Confirmed(v) {
			t.Fatalf("change %d", i)
		}
	}
	o.Status = f.Live
	o.Links = []f.Link{link}
	if validateObject(o, p) == nil || Allowed(q, o) {
		t.Fatal("event on live object")
	}
	now := link
	now.Change = f.NameChange{}
	now.Visibility, now.Proven = f.Visible, true
	o.Links = []f.Link{now}
	if validateObject(o, p) != nil || !Allowed(q, o) {
		t.Fatal("independent current path")
	}
}
