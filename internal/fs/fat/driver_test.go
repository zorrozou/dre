package fat

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func tiny12() []byte {
	b := make([]byte, 400*512)
	b[0], b[2], b[13], b[16], b[21], b[510], b[511] = 0xeb, 0x90, 1, 2, 0xf8, 0x55, 0xaa
	le.PutUint16(b[11:], 512)
	le.PutUint16(b[14:], 1)
	le.PutUint16(b[17:], 16)
	le.PutUint16(b[19:], 400)
	le.PutUint16(b[22:], 2)
	// The type hint is deliberately wrong. Geometry is authoritative.
	copy(b[54:], "FAT32   ")
	for _, at := range []int{512, 1536} {
		copy(b[at:], []byte{0xf8, 0xff, 0xff})
		b[at+511], b[at+512] = 0x50, 0 // 341 -> 5
		b[at+7], b[at+8] = 0xf0, 0xff  // 5 -> end
	}
	root := b[5*512:]
	copy(root, []byte("FRAGMENTBIN"))
	le.PutUint16(root[26:], 341)
	le.PutUint32(root[28:], 517)
	copy(root[32:], []byte("EMPTY   DAT"))
	copy(b[346*512-5:], "front")
	copy(b[9*512:], "after")
	return b
}
func asVolume(t *testing.T, raw []byte, gaps ...f.Span) f.Volume {
	t.Helper()
	v, e := f.ReaderView("image", "1", bytes.NewReader(raw), int64(len(raw)), gaps)
	if e != nil {
		t.Fatal(e)
	}
	vol, e := f.NewVolume("v", "1", []f.Member{{ID: "data", Role: "data", Version: "1", Size: int64(len(raw)), View: v}})
	if e != nil {
		t.Fatal(e)
	}
	return vol
}
func TestClassicSectorBoundaryAndResume(t *testing.T) {
	d := Driver{}
	ctx := t.Context()
	raw := tiny12()
	for count := 0; count <= 2; count++ {
		gaps := []f.Span{{Offset: 1024, Length: 1}, {Offset: 2048, Length: 1}}
		v := asVolume(t, raw, gaps[:count]...)
		p, e := d.Probe(ctx, v)
		if e != nil || !p.Matched || p.Unsupported != "" {
			t.Fatal(e, p)
		}
		scan, e := d.Open(ctx, v, p)
		if e != nil {
			t.Fatal(e)
		}
		first, e := scan.Next(ctx, 0, 1)
		if e != nil || first.Next != 1 || first.Done || len(first.Objects) != 1 {
			t.Fatal(e, first)
		}
		second, e := scan.Next(ctx, 1, 1)
		if e != nil || !second.Done || len(second.Objects) != 1 || second.Objects[0].Size != 0 {
			t.Fatal(e, second)
		}
		again, e := d.Open(ctx, v, p)
		if e != nil {
			t.Fatal(e)
		}
		after, e := again.Next(ctx, 1, 1)
		if e != nil || !reflect.DeepEqual(second, after) {
			t.Fatal(e, after)
		}
		if _, e = again.Next(ctx, 3, 10); !errors.Is(e, f.ErrRange) {
			t.Fatal(e)
		}
		x := first.Objects[0]
		if x.Links[0].Path != "FRAGMENT.BIN" || !x.Links[0].Proven {
			t.Fatal(x)
		}
		file, e := v.MapObject("candidate", x)
		if e != nil {
			t.Fatal(e)
		}
		b, ok, e := f.Exact(ctx, file, 507, 10)
		if e != nil || ok != (count < 2) || ok && string(b) != "frontafter" {
			t.Fatal(ok, e, b)
		}
		cancel, stop := context.WithCancel(ctx)
		stop()
		if _, e = again.Next(cancel, 0, 1); !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
	}
}
func TestClassicMarkersAndInvalidGeometry(t *testing.T) {
	for _, bits := range []int{12, 16, 32} {
		d := volume{bits: bits}
		mask := d.mask()
		for value, want := range map[uint64]string{0: "free", 1: "reserved", 2: "next", mask - 16: "next", mask - 15: "reserved", mask - 8: "bad", mask - 7: "end", mask: "end"} {
			if string(d.classicLink(value).Status) != want {
				t.Fatal(bits, value, want)
			}
		}
		if bits == 32 && d.classicLink(0xa0000002).Target != 2 {
			t.Fatal("high bits not masked")
		}
	}
	for _, bad := range []int{0, 12, 13, 14, 16, 17, 21, 22, 510} {
		raw := tiny12()
		if bad == 12 {
			raw[bad] = 3
		} else {
			raw[bad] = 0
		}
		p, e := (Driver{}).Probe(t.Context(), asVolume(t, raw))
		if e != nil || p.Matched && p.Unsupported == "" {
			t.Fatal(bad, p, e)
		}
	}
	raw := tiny12()
	raw[512], raw[1536] = 0, 0
	p, e := (Driver{}).Probe(t.Context(), asVolume(t, raw))
	if e != nil || !p.Matched || p.Unsupported == "" {
		t.Fatal(e, p)
	}
}
func TestCrosslinkedActiveOwners(t *testing.T) {
	raw := tiny12()
	slot := raw[5*512+32:]
	le.PutUint16(slot[26:], 5)
	le.PutUint32(slot[28:], 5)
	vol := asVolume(t, raw)
	d := Driver{}
	p, e := d.Probe(t.Context(), vol)
	if e != nil {
		t.Fatal(e)
	}
	scanner, e := d.Open(t.Context(), vol, p)
	if e != nil {
		t.Fatal(e)
	}
	batch, e := scanner.Next(t.Context(), 0, 3)
	if e != nil || len(batch.Objects) != 2 || len(batch.Issues) == 0 {
		t.Fatal(e, batch)
	}
	a, b := batch.Objects[0], batch.Objects[1]
	if len(a.Runs) != 2 || a.Runs[0].State != f.Data || a.Runs[1].State != f.Missing || b.Runs[0].State != f.Missing {
		t.Fatal(a, b)
	}
}
func FuzzDirectory(t *testing.F) {
	t.Add(bytes.Clone(tiny12()[5*512 : 6*512]))
	t.Add(append(bytes.Repeat([]byte{0xe5}, 11), 0xf))
	t.Fuzz(func(t *testing.T, b []byte) {
		if len(b) > 4096 {
			return
		}
		var slots []slot
		for i := 0; i+32 <= len(b); i += 32 {
			slots = append(slots, slot{int64(i), b[i : i+32]})
		}
		d := volume{bits: 32}
		err := d.parseDirectory(slots, func(n file) error {
			if n.name != "" && !fatName(n.name) || n.deleted && n.alias != "" {
				t.Fatal(n)
			}
			return nil
		}, func(int64, string) {})
		if err != nil {
			t.Fatal(err)
		}
	})
}
