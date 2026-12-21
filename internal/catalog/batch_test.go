package catalog

import (
	"errors"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"testing"
)

func TestBatchBoundary(t *testing.T) {
	p := f.Probe{Matched: true, VolumeID: "x"}
	for _, bad := range []f.Probe{{Matched: true}, {Reason: "\xff"}, {BlockSize: -1}, {Unsupported: "\x00"}} {
		if CheckProbe(bad) == nil {
			t.Fatal(bad)
		}
	}
	for _, bad := range []f.Batch{{Next: 4}, {Next: 2, Done: true}, {Next: 5, Issues: []f.Finding{{Reason: "\xff"}}}, {Done: true, Issues: make([]f.Finding, 129)}} {
		if _, e := CopyBatch(p, 4, 1, bad); e == nil {
			t.Fatal(bad)
		}
	}
	link := f.Link{Path: "docs/a", Visibility: f.Visible, Proven: true, Reason: "full path"}
	run := f.Run{State: f.Data, Member: "data", Span: f.Span{Length: 1}}
	obj := f.Object{Key: f.Key{Volume: "x", Object: "1"}, Status: f.Live, Size: 1}
	batch := f.Batch{Done: true, Objects: []f.Object{obj}}
	raw := &batch.Objects[0]
	raw.Links = []f.Link{link}
	raw.Runs = []f.Run{run}
	good, e := CopyBatch(p, 4, 1, batch)
	if e != nil || good.Next != 4 {
		t.Fatal(e, good)
	}
	raw.Links[0].Path = "docs/\xff"
	if _, e = CopyBatch(p, 4, 1, batch); !errors.Is(e, f.ErrCorrupt) {
		t.Fatal(e)
	}
	raw.Links[0] = link
	raw.Runs[0].Member = "d\xff"
	if _, e = CopyBatch(p, 4, 1, batch); !errors.Is(e, f.ErrCorrupt) {
		t.Fatal(e)
	}
	raw.Runs[0] = run
	raw.Runs[0].Unit = &f.Unit{Codec: "zlib", Inputs: []f.EncodedRange{{Member: "\xff"}}}
	if _, e = CopyBatch(p, 4, 1, batch); !errors.Is(e, f.ErrCorrupt) {
		t.Fatal(e)
	}
	if good.Objects[0].Links[0] != link || good.Objects[0].Runs[0] != run {
		t.Fatal("driver aliases retained")
	}
}

func FuzzPathCopy(fz *testing.F) {
	for _, name := range []string{"ok", "\xff", "../dir", "ok/\x00", "路径", "dir/../x", "a:b", "a\\b"} {
		fz.Add(name)
	}
	fz.Fuzz(func(t *testing.T, name string) {
		if len(name) > 5000 {
			return
		}
		p := f.Probe{Matched: true, VolumeID: "v"}
		obj := f.Object{Key: f.Key{Volume: "v", Object: "1"}, Status: f.Live, Links: []f.Link{{Path: name, Visibility: f.Visible, Proven: true, Reason: "checked"}}}
		b, e := CopyBatch(p, 0, 1, f.Batch{Objects: []f.Object{obj}, Done: true})
		if e == nil {
			link := b.Objects[0].Links[0]
			if link.Path != name || !Confirmed(link) {
				t.Fatal(link)
			}
		} else if SafePath(name) {
			t.Fatal(e)
		}
	})
}
