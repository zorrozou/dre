package export

import (
	"bytes"
	"github.com/zorrozou/dre/internal/catalog"
	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"testing"
)

func TestPartialGrantEvenWhenFullyReadable(t *testing.T) {
	ctx := t.Context()
	v, e := f.ReaderView("disk", "1", bytes.NewReader([]byte("abcdef")), 6, nil)
	if e != nil {
		t.Fatal(e)
	}
	vol, e := catalog.Volume(v)
	if e != nil {
		t.Fatal(e)
	}
	file := c.Object{Status: f.Historical, Size: 4, RequirePartial: true, Key: f.Key{Volume: "old", Object: "12"}, Runs: []f.Run{{Span: f.Span{Length: 4}, Physical: 1, Member: "data", State: f.Data}}}
	p := c.PlanSpec{Request: c.Request{MaxRecord: 1024, MaxExpanded: 1024}, View: v.Descriptor(), Filesystems: []f.Spec{{Name: "test", Version: "1"}}}
	probe := f.Probe{VolumeID: "old", Matched: true}
	x, e := catalog.File(ctx, vol, p.Request, "test", probe, file)
	if e != nil || x.Grade != "partial" || x.Disposition != "withheld" || x.Readable != 4 {
		t.Fatal(e, x)
	}
	p.Request.AllowPartial = true
	x, e = catalog.File(ctx, vol, p.Request, "test", probe, file)
	if e != nil || x.Grade != "partial" || x.Disposition != "fragments" {
		t.Fatal(e, x)
	}
	parts, e := Parts(p, x, v)
	if e != nil || len(parts) != 1 || parts[0].Logical.Length != 4 {
		t.Fatal(e, parts)
	}
	p.Request.AllowPartial = false
	if _, e = Parts(p, x, v); e == nil {
		t.Fatal("grant lost")
	}
	p.Request.AllowPartial = true
	x.Grade = "mapped"
	x.Disposition = "mapped"
	if _, e = Parts(p, x, v); e == nil {
		t.Fatal("promoted")
	}
	for _, q := range []c.Request{{AllowPartial: true, Directory: "dir"}, {AllowPartial: true, MatchSHA256: []string{"digest"}}, {AllowPartial: true, ExpectedFile: &c.ExpectedFile{}}} {
		if catalog.Allowed(q, file) {
			t.Fatal(q)
		}
	}
	for _, edit := range []func(*c.Object){
		func(o *c.Object) { o.Status = f.Live }, func(o *c.Object) { o.RequireDigest = true }, func(o *c.Object) { o.Links = []f.Link{{Path: "unproven"}} }, func(o *c.Object) { o.Size = 0; o.Runs = nil }, func(o *c.Object) { o.Fragment = &f.Span{Length: 4} },
	} {
		bad := file
		edit(&bad)
		if _, e = catalog.File(ctx, vol, p.Request, "test", probe, bad); e == nil {
			t.Fatal(bad)
		}
	}
}
