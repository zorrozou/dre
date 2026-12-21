package iso9660

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"slices"
	"testing"

	media "github.com/zorrozou/dre/internal/media/iso9660"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func dual32(b []byte, x uint32) {
	binary.LittleEndian.PutUint32(b, x)
	binary.BigEndian.PutUint32(b[4:], x)
}
func dir(label byte, where uint32) []byte {
	b := make([]byte, 34)
	b[0] = 34
	dual32(b[2:], where)
	dual32(b[10:], block)
	b[25] = 2
	b[28], b[31], b[32], b[33] = 1, 1, 1, label
	return b
}

func TestMethods(t *testing.T) {
	base := Driver{}
	args := []string{"primary", "rock-ridge"}
	drv, e := base.SelectMethods(args)
	if e != nil {
		t.Fatal(e)
	}
	args[0] = "else"
	if len(base.modes) != 0 || !slices.Equal(drv.(Driver).modes, []string{"primary", "rock-ridge"}) {
		t.Fatal("mutable configuration")
	}
	for _, bad := range [][]string{nil, {"other"}, {"primary", "primary"}} {
		if _, e := base.SelectMethods(bad); !errors.Is(e, f.ErrRange) {
			t.Fatal(e)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := base.Probe(ctx, f.Volume{}); e != context.Canceled {
		t.Fatal(e)
	}
	scan := &scanner{}
	if _, e := scan.Next(ctx, 0, 1); e != context.Canceled {
		t.Fatal(e)
	}
	if _, e := scan.Next(t.Context(), 1, 1); e != f.ErrRange {
		t.Fatal(e)
	}
	if _, e := scan.Next(t.Context(), 0, 0); e != f.ErrRange {
		t.Fatal(e)
	}
}
func TestMultiExtent(t *testing.T) {
	rec := record{at: 1500, start: 30000, size: block, flags: 128, label: "FILE.BIN;1"}
	tail := record{at: 1544, start: 22000, size: 178, label: rec.label}
	if got, ok := takeFile([]record{rec, tail, tail}); !ok || len(got) != 2 {
		t.Fatal(got)
	}
	alt := tail
	alt.flags = 4
	for _, list := range [][]record{nil, {rec}, {rec, rec}, {rec, alt}, {rec, {label: "X", size: 1}}, {rec, {label: rec.label}}, {rec, {label: rec.label, flags: 2, size: block}}} {
		if _, ok := takeFile(list); ok {
			t.Fatal(list)
		}
	}
}
func FuzzDirectory(fz *testing.F) {
	seed := append(dir(0, 25), dir(1, 25)...)
	dual32(seed[10:], 2*block)
	dual32(seed[44:], 2*block)
	data := dir('Z', 35)
	data[25] = 0
	fz.Add(append(seed, data...))
	fz.Add([]byte{34, 0, 1})
	fz.Fuzz(func(t *testing.T, b []byte) {
		if len(b) > block*2 {
			return
		}
		buf := make([]byte, block*2)
		copy(buf, b)
		rows, e := parseDirectory(t.Context(), buf, 25*block, 128*block)
		if e == nil {
			if len(rows) < 2 || rows[0].start != 25*block || rows[0].size != block*2 {
				t.Fatal(rows)
			}
			for _, r := range rows {
				if r.at < 25*block || r.at >= 27*block || r.start < 0 || r.size < 0 || r.start+r.size > 128*block || r.label == "" {
					t.Fatal(r)
				}
			}
		}
		if len(b) > 255 {
			return
		}
		r, ok := decodeRecord(b, 100, 128*block)
		if ok && (r.at != 100 || len(r.label) == 0 || r.start+r.size > 128*block || r.more() && r.dir()) {
			t.Fatal(r)
		}
	})
}

func FuzzNamespaces(fz *testing.F) {
	fz.Add([]byte{1, 0, 22, 0, 0, 0, 1, 0, 0, 0})
	fz.Add([]byte("NM\x09\x01\x00abcd"))
	fz.Add([]byte("SP\x07\x01\xbe\xef\x00"))
	fz.Add([]byte("CE\x1c\x01\x16\x00\x00\x00\x00\x00\x00\x16\x00\x00\x00\x00\x00\x00\x00\x00\x08\x00\x00\x00\x00\x00\x00\x08"))
	backing := make([]byte, 64*block)
	view, e := f.ReaderView("data", "1", bytes.NewReader(backing), int64(len(backing)), nil)
	if e != nil {
		fz.Fatal(e)
	}
	desc := media.Descriptor{Size: int64(len(backing)), Root: 22 * block, RootBytes: block}
	fz.Fuzz(func(t *testing.T, b []byte) {
		if len(b) > 2*block {
			return
		}
		tree := tree{disk: &disk{set: media.Set{Main: desc, End: 18 * block}, m: f.Member{ID: "data", View: view, Size: desc.Size}}, continuations: map[int64]bool{}}
		x, e := tree.systemUse(t.Context(), b)
		if e == nil && len(x.alt) > 255 {
			t.Fatal(x)
		}
		paths, e := decodePaths(t.Context(), b, binary.LittleEndian, desc)
		if e == nil {
			if len(paths) == 0 || paths[0].at != desc.Root {
				t.Fatal(paths)
			}
			seen := map[int64]bool{}
			for i, p := range paths {
				if seen[p.at] || p.at < 18*block || p.at >= desc.Size || i > 0 && !seen[p.parent] {
					t.Fatal(p)
				}
				seen[p.at] = true
			}
		}
	})
}
