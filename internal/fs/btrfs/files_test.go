package btrfs

import (
	"context"
	"errors"
	"io"
	"reflect"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestOfflineCursorAndPathProof(t *testing.T) {
	ctx := t.Context()
	img := fixture(t, "volume.img")
	d := openTest(t, img)
	v := d.vol
	var drv Driver
	p, err := drv.Probe(ctx, v)
	if err != nil {
		t.Fatal(err)
	}
	scan, err := drv.Open(ctx, v, p)
	if err != nil {
		t.Fatal(err)
	}
	a, err := scan.Next(ctx, 0, 3)
	if err != nil || len(a.Objects) != 3 || a.Done || a.Next != 3 || len(a.Issues) != 0 {
		t.Fatal(a, err)
	}
	b, err := scan.Next(ctx, a.Next, 100)
	if err != nil || !b.Done || b.Next != 8 {
		t.Fatal(b, err)
	}
	again, err := drv.Open(ctx, v, p)
	if err != nil {
		t.Fatal(err)
	}
	c, err := again.Next(ctx, a.Next, 100)
	if err != nil || !reflect.DeepEqual(b, c) {
		t.Fatal(err, "non-deterministic restart")
	}
	if _, e := again.Next(ctx, 9, 1); !errors.Is(e, f.ErrRange) {
		t.Fatal(e)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, e := again.Next(cancelled, 1, 1); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	p.VolumeID = "other"
	if _, e := drv.Open(ctx, v, p); !errors.Is(e, f.ErrCorrupt) {
		t.Fatal(e)
	}
	if e := d.layout(ctx); e != nil {
		t.Fatal(e)
	}
	// Damage both metadata replicas identically and recompute checksums.
	// A structurally valid leaf cannot vouch for an inconsistent parent.
	runs, err := d.locations(ctx, f.Span{Offset: d.roots[5].address, Length: d.node}, metadata)
	if err != nil {
		t.Fatal(err)
	}
	var patched io.ReaderAt = img
	for _, r := range runs {
		patched = patch(t, patched, r.Physical, d.node, func(buf []byte) {
			for i := 0; i < int(u32(buf, 96)); i++ {
				pos := header + i*25
				k := parseKey(buf[pos:])
				at := header + int(u32(buf, pos+17))
				n := int(u32(buf, pos+21))
				if k.typ == 12 && n == 14 && string(buf[at+10:at+n]) == "docs" {
					le.PutUint64(buf[at:], 123)
					seal(buf)
					return
				}
			}
			t.Fatal("docs reference not found")
		})
	}
	v = volume(t, patched)
	p, e := drv.Probe(ctx, v)
	if e != nil {
		t.Fatal(e)
	}
	scan, e = drv.Open(ctx, v, p)
	if e != nil {
		t.Fatal(e)
	}
	batch, e := scan.Next(ctx, 0, 8)
	if e != nil || len(batch.Objects) != 8 || len(batch.Issues) == 0 {
		t.Fatal(e, batch.Issues)
	}
	for _, o := range batch.Objects {
		if (o.Key.Tree == "5") != (len(o.Links) == 0) {
			t.Fatal("unbound path or subvolume affected", o.Key)
		}
	}
}

func TestHolesAndExtentAccounting(t *testing.T) {
	ctx := t.Context()
	d := &disk{format: format{sector: 4096, features: 0x200}}
	n := &inode{id: 303, size: 16384}
	x := file{tree: 5, root: root{edge: edge{gen: 3}}, n: n}
	out, err := d.object(ctx, x)
	if err != nil || len(out.Runs) != 1 || out.Runs[0].State != f.Zero || out.Runs[0].Length != n.size {
		t.Fatal(out.Runs, err)
	}
	d.features = 0
	out, err = d.object(ctx, x)
	if err != nil || out.Runs[0].State != f.Missing {
		t.Fatal(err)
	}
	d.features = 0x200
	n.allocated = 4096
	out, err = d.object(ctx, x)
	if err != nil || out.Unresolved == "" || out.Runs[0].State != f.Missing {
		t.Fatal("missing extent disguised as a hole")
	}
	p := make([]byte, 53)
	p[20] = 2
	for _, i := range []int{8, 29, 45} {
		le.PutUint64(p[i:], 4096)
	}
	le.PutUint64(p[21:], 1<<20)
	n.extents = []extent{{4096, item{raw: p}}}
	out, err = d.object(ctx, x)
	if err != nil || len(out.Runs) != 3 || out.Runs[1].State != f.Zero || out.Runs[1].Offset != 4096 {
		t.Fatal(out.Runs, err)
	}
	for _, v := range [][]byte{nil, p[:20], p[:52], append(append([]byte(nil), p...), 1)} {
		n.extents[0].raw = v
		out, err = d.object(ctx, x)
		if err != nil || out.Unresolved == "" {
			t.Fatal(out, err)
		}
	}
}

func TestRootKeySeparatesSnapshotCreationFromGeneration(t *testing.T) {
	r := root{edge: edge{gen: 17}, rootKey: 10}
	v := make([]byte, 439)
	le.PutUint64(v[239:], 17)
	le.PutUint64(v[303:], 10)
	if !r.validRootKey(257, v) || r.validRootKey(5, v) || r.validRootKey(7, v) || r.validRootKey(257, v[:239]) {
		t.Fatal("root key scope")
	}
	le.PutUint64(v[303:], 11)
	if r.validRootKey(257, v) {
		t.Fatal("creation transaction mismatch")
	}
	r.rootKey = 18
	le.PutUint64(v[303:], 18)
	if r.validRootKey(257, v) {
		t.Fatal("future root key accepted")
	}
}
