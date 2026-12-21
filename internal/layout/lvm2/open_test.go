package lvm2

import (
	"bytes"
	"context"
	"errors"
	"math/rand/v2"
	"testing"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

func makeVolume(t *testing.T) (*content.Source, []byte) {
	t.Helper()
	b := make([]byte, 2<<20)
	label := b[512:1024]
	copy(label, "LABELONE")
	le.PutUint64(label[8:], 1)
	le.PutUint32(label[20:], 32)
	copy(label[24:], "LVM2 001")
	copy(label[32:], bytes.Repeat([]byte{'b'}, 32))
	le.PutUint64(label[64:], uint64(len(b)))
	le.PutUint64(label[72:], 1<<20)
	le.PutUint64(label[104:], 4096)
	le.PutUint64(label[112:], (1<<20)-4096)
	le.PutUint32(label[16:], checksum(label[20:]))
	header := b[4096:4608]
	copy(header[4:], " LVM2 x[5A%r0N*>")
	le.PutUint32(header[20:], 1)
	le.PutUint64(header[24:], 4096)
	le.PutUint64(header[32:], (1<<20)-4096)
	le.PutUint64(header[40:], 512)
	le.PutUint64(header[48:], uint64(len(meta)+1))
	le.PutUint32(header[56:], checksum([]byte(meta+"\x00")))
	le.PutUint32(header, checksum(header[4:]))
	copy(b[4608:], meta)
	ref := b[(1<<20)+65536 : (1<<20)+4*65536]
	for i := range ref {
		ref[i] = byte(i*153 + i/65521)
	}
	src, e := content.NewSource(bytes.NewReader(b), "disk", c.ViewDescriptor{ID: "disk", Version: "test", Read: c.Span{Length: int64(len(b))}}, nil, 971, 0)
	if e != nil {
		t.Fatal(e)
	}
	return src, ref
}

func TestUnalignedReads(t *testing.T) {
	ctx := context.Background()
	src, ref := makeVolume(t)
	input := map[string]content.View{"disk": src}
	d := c.ViewDescriptor{ID: "target", Version: "test", Parents: []string{"disk"}}
	o := c.LVMOptions{LV: "vol"}
	v, proof, e := Open(ctx, d, input, o, 0)
	if e != nil || src.ReadBytes() != 2048+512+int64(len(meta)+1) {
		t.Fatal(e, src.ReadBytes())
	}
	d.Parents[0] = "renamed"
	proof.Group.PVs[0].Start = 0
	proof.Group.LVs[0].Segments[0].Columns[0].Start = 0
	delete(input, "disk")
	if v.Descriptor().Parents[0] != "disk" || v.Descriptor().ID != "target" {
		t.Fatal(v.Descriptor())
	}
	rng := rand.New(rand.NewPCG(123, 456))
	for i := 0; i < 1000; i++ {
		start := rng.IntN(len(ref))
		n := 1 + rng.IntN(min(7003, len(ref)-start))
		b, ok, e := content.Exact(ctx, v, int64(start), int64(n))
		if e != nil || !ok || !bytes.Equal(b, ref[start:start+n]) {
			t.Fatal(i, start, n, e)
		}
	}
	if e := v.Read(ctx, c.Span{Offset: int64(len(ref)), Length: 1}, func(content.Piece) error { return nil }); !errors.Is(e, c.ErrRange) {
		t.Fatal(e)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if e := v.Read(cancelled, c.Span{Length: 1}, func(content.Piece) error { return nil }); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}

func TestLVMOptions(t *testing.T) {
	for _, o := range []c.LVMOptions{{LV: ""}, {LV: "../x"}, {LV: "home", Digest: "xyz"}, {LV: "home", VG: "short"}, {LV: "home", ID: "short"}, {LV: "home", Backup: "config"}} {
		if ValidateOptions(o) == nil {
			t.Fatal(o)
		}
	}
}
