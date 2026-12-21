package engine_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"testing"

	"github.com/zorrozou/dre/internal/engine"
	"github.com/zorrozou/dre/internal/testkit"
	d "github.com/zorrozou/dre/pkg/dre"
)

func TestPartitionGrantAndResume(t *testing.T) {
	data := make([]byte, 4<<20)
	data[510] = 0x55
	data[511] = 0xaa
	original := testkit.Envelope(120)
	for slot, first := range []int{2048, 4096} {
		at := 446 + slot*16
		data[at+4] = 0x83
		binary.LittleEndian.PutUint32(data[at+8:], uint32(first))
		binary.LittleEndian.PutUint32(data[at+12:], 1024)
		copy(data[first*512+41:], original)
	}
	q := sample(t, data)
	q.Partition = 2
	q.Drivers = []string{"lucene"}
	q.Gaps = []d.Span{{Offset: 1 << 20, Length: 4096}}
	p, g := plan(t, q)
	ctx := context.Background()
	altered := p
	altered.Request.Partition = 1
	if _, e := d.Run(ctx, altered, g); e == nil {
		t.Fatal("alternate partition accepted")
	}
	stop := errors.New("pause")
	_, e := engine.Run(ctx, p, g, false, func(ev string) error {
		if ev == "batch" {
			return stop
		}
		return nil
	})
	if !errors.Is(e, stop) {
		t.Fatal(e)
	}
	r, e := d.Resume(ctx, p, g)
	if e != nil || r.Summary.Status != "completed" || len(r.Receipts) != 1 || len(r.Candidates) != 1 || r.Layout.Selected.Number != 2 || r.Summary.Scanned != 512<<10 || len(r.Summary.Gaps) != 0 {
		t.Fatal(r, e)
	}
	if r.Candidates[0].Content[0].Physical != 2<<20+41 || !bytes.Equal(read(t, target(p, r.Receipts[0].File)), original) {
		t.Fatal("neighbouring partition")
	}
}
func TestLayoutAuthority(t *testing.T) {
	q := sample(t, make([]byte, 4096))
	q.LayoutOnly = true
	p, g := plan(t, q)
	if len(p.Request.Drivers) != 0 || len(p.Filesystems) != 0 {
		t.Fatal("implicit recovery")
	}
	r, e := d.Run(context.Background(), p, g)
	if e != nil || r.Layout.Status != "unknown" || r.Summary.Status != "partial" || len(r.Candidates) > 0 {
		t.Fatal(r, e)
	}
	for _, change := range []func(*d.Request){
		func(q *d.Request) { q.Partition = 1 }, func(q *d.Request) { q.IncludeLive = true }, func(q *d.Request) { q.Drivers = []string{"lucene"} },
		func(q *d.Request) { q.SectorSize = 520 }, func(q *d.Request) { q.Directory = "project" }, func(q *d.Request) { q.AllowPartial = true },
	} {
		other := q
		change(&other)
		if _, e := d.Plan(other); e == nil {
			t.Fatal("conflicting layout and recovery grant")
		}
	}
}
