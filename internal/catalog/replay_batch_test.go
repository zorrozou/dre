package catalog

import (
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"testing"
)

func TestReplayWindowBatch(t *testing.T) {
	p := f.Probe{Matched: true, VolumeID: "v"}
	w := f.ReplayWindow{Bits: 32, First: 0, Last: 0, Count: 1, RingStart: 1, RingEnd: 4, Head: 1, Recent: []f.ReplayCommit{{Start: 3, Commit: 3, Blocks: 1}}}
	b := f.Batch{Replay: &w, Done: true}
	out, e := CopyBatch(p, 0, 1, b)
	if e != nil || out.Replay == nil || !out.Replay.Valid() {
		t.Fatal(e, out)
	}
	for _, bad := range []f.Batch{
		{Replay: &w, Done: true, Next: 1}, {Replay: &w, Done: false, Next: 1}, {Replay: &w, Done: true, Objects: []f.Object{{}}},
		{Replay: &w, Done: true, Issues: []f.Finding{{Result: "unavailable"}}},
	} {
		if _, e := CopyBatch(p, 0, 1, bad); e == nil {
			t.Fatal("mixed result")
		}
	}
	if _, e := CopyBatch(p, 1, 1, b); e == nil {
		t.Fatal("later batch")
	}
	w.Recent[0].Blocks = 0
	if _, e := CopyBatch(p, 0, 1, b); e == nil || !out.Replay.Valid() {
		t.Fatal("driver retained a mutable batch")
	}
}
