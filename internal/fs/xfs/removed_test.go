package xfs

import (
	"bytes"
	"context"
	"errors"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/history"
)

// A block directory with two dirty runs. Its middle is not present.
func dirImage() (*disk, []byte, []byte, []byte) {
	d := &disk{geometry: geometry{meta: bytes.Repeat([]byte{71}, 16), ftype: true, block: 512, dirBlock: 512, blocks: 256, id: "lab"}}
	h := make([]byte, 24)
	le.PutUint16(h, 0x123c)
	le.PutUint16(h[2:], 3)
	le.PutUint16(h[4:], 10<<11)
	le.PutUint16(h[6:], 1)
	le.PutUint64(h[8:], 100)
	le.PutUint32(h[16:], 1)
	le.PutUint32(h[20:], 9)
	a, z := make([]byte, 128), make([]byte, 128)
	copy(a, "XDB3")
	be.PutUint64(a[8:], 100)
	copy(a[24:], d.meta)
	be.PutUint64(a[40:], 224)
	for _, r := range []struct {
		off  int
		no   uint64
		name string
		kind byte
	}{{64, 224, ".", 2}, {80, 128, "..", 2}, {96, 309, "a", 1}} {
		p := a[r.off:]
		be.PutUint64(p, r.no)
		p[8] = byte(len(r.name))
		copy(p[9:], r.name)
		p[9+len(r.name)] = r.kind
		be.PutUint16(p[14:], uint16(r.off))
	}
	// The hash ordering is ".", "a", "..".
	for i, x := range []uint32{46, 8, 97, 12, 5934, 10, 3, 0} {
		be.PutUint32(z[96+4*i:], x)
	}
	return d, h, a, z
}

func TestHistoryBlockDirectory(t *testing.T) {
	ctx := context.Background()
	d, h, a, z := dirImage()
	at := history.Stamp{Timeline: "xlog/lab", Order: 8}
	b, e := journalPage(ctx, at, h, [][]byte{a, z})
	if e != nil {
		t.Fatal(e)
	}
	rows, e := d.indexedNames(ctx, b, 51200, 224, 128)
	if e != nil || len(rows) != 1 || rows[0] != (entry{number: 309, kind: 1, name: "a"}) {
		t.Fatal(rows, e)
	}
	if _, e = b.Read(ctx, f.Span{Offset: 127, Length: 2}); !errors.Is(e, f.ErrGap) {
		t.Fatal(e)
	}
	for _, x := range []uint32{1, 5, 11, 15, 25, 0} {
		bad := bytes.Clone(h)
		le.PutUint32(bad[20:], x)
		buf, e := journalPage(ctx, at, bad, [][]byte{a, z})
		if e == nil {
			if _, e = d.indexedNames(ctx, buf, 51200, 224, 128); e == nil {
				t.Fatal("unjustified leaf", x)
			}
		}
	}
	if _, e = d.indexedNames(ctx, b, 51200, 224, 127); e == nil {
		t.Fatal("parent")
	}
	if _, e = d.indexedNames(ctx, b, 51200, 225, 128); e == nil {
		t.Fatal("owner")
	}
	if _, e = d.indexedNames(ctx, b, 50688, 224, 128); e == nil {
		t.Fatal("position")
	}
	r := logRecord{lsn: 8, buffers: [][][]byte{{h, a, z}}}
	if e = d.rememberDirectories(ctx, r); e != nil {
		t.Fatal(e)
	}
	k := dirVersion{8, 51200}
	if d.dirPages[k] == nil {
		t.Fatal("unavailable block")
	}
	if e = d.rememberDirectories(ctx, r); e != nil || d.dirPages[k] != nil {
		t.Fatal("accepted conflicting duplicate")
	}
}

func FuzzLoggedDirectory(fz *testing.F) {
	_, h, a, z := dirImage()
	fz.Add(h, a, z)
	fz.Add([]byte{}, []byte{}, []byte{})
	fz.Fuzz(func(t *testing.T, h, a, z []byte) {
		if len(h) > 160 || len(a)+len(z) > 4096 {
			return
		}
		ctx := context.Background()
		b, e := journalPage(ctx, history.Stamp{Timeline: "directory", Order: 22}, h, [][]byte{a, z})
		if e != nil {
			return
		}
		d, _, _, _ := dirImage()
		rows, e := d.indexedNames(ctx, b, 51200, 224, 128)
		if e != nil && len(rows) > 0 {
			t.Fatal("partial names on failure")
		}
		seen := map[string]bool{}
		for _, r := range rows {
			if seen[r.name] || r.name == "." || r.name == ".." || r.name == "" || r.number == 0 {
				t.Fatal("invalid index")
			}
			seen[r.name] = true
		}
	})
}
