package xfs

import (
	"errors"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"strings"
	"testing"
)

func TestRepairMethodsAndBinding(t *testing.T) {
	x := secondaries()
	b := x[:512]
	copy(b, x[toyStride:])
	v, _ := testGroups(t, x)
	ctx := t.Context()
	orig, err := (Driver{}).Probe(ctx, v)
	if err != nil || !orig.Matched || orig.Unsupported != "" {
		t.Fatal(orig, err)
	}
	be.PutUint32(b[216:], 0x10)
	checksumSector(b, 224)
	for i := 0; i < 1<<12; i++ {
		m := methodSet(i)
		want := m == 0 || m == standard || m == journalOnly || m == withoutLog
		cfg := Driver{methods: m}
		p, err := cfg.Probe(ctx, v)
		if err != nil || !p.Matched || (p.Unsupported == "") != want ||
			!strings.Contains(p.Reason+p.Unsupported, "NEEDSREPAIR") || p == orig {
			t.Fatal(m, p, err)
		}
		if _, err = cfg.Open(ctx, v, orig); !errors.Is(err, f.ErrCorrupt) {
			t.Fatal(m, err)
		}
	}
	for _, cfg := range []Driver{{backup: true}, {surviving: true}, {truncated: true}} {
		if _, p, e := cfg.decodeSB(b, int64(len(x)), false); e != nil || p.Unsupported == "" {
			t.Fatal(cfg, p, e)
		}
	}
	if _, p, e := decodeSB(b, int64(len(x)), true); e != nil || p.Unsupported == "" {
		t.Fatal(p, e)
	}
	for _, bits := range []uint32{0x40, 0x80, 0x100, 0x80000000} {
		be.PutUint32(b[216:], bits|0x10)
		checksumSector(b, 224)
		if _, p, e := decodeSB(b, int64(len(x)), false); e != nil || p.Unsupported == "" {
			t.Fatal(bits, p, e)
		}
	}
	b[224] ^= 1
	if _, p, e := decodeSB(b, int64(len(x)), false); e != nil || !strings.Contains(p.Unsupported, "checksum") {
		t.Fatal(p, e)
	}
}

func TestRepairLinks(t *testing.T) {
	o := f.Object{Links: []f.Link{
		{Path: "a", Visibility: f.Visible, Proven: true},
		{Path: "b", Visibility: f.Deleted, Reason: "stale", Proven: true},
		{Path: "c", Visibility: f.Deleted, Reason: "historical alias"},
	}}
	markRepair(&o)
	if len(o.Evidence) != 1 || o.Evidence[0] != repairFinding() {
		t.Fatal(o)
	}
	for i, l := range o.Links {
		if l.Proven || !strings.Contains(l.Reason, "NEEDSREPAIR") || l.Path != string(rune('a'+i)) {
			t.Fatal(l)
		}
	}
	if !strings.Contains(o.Links[1].Reason, "stale") || !strings.Contains(o.Links[2].Reason, "historical alias") {
		t.Fatal(o)
	}
}

func FuzzRepairSB(fz *testing.F) {
	fz.Add(uint32(0), uint16(0), false)
	fz.Add(uint32(0x21), uint16(standard), false)
	fz.Add(uint32(0x10), uint16(withoutLog), true)
	fz.Add(uint32(0x10), uint16(currentOnly), false)
	x := secondaries()
	fz.Fuzz(func(t *testing.T, bits uint32, method uint16, secondary bool) {
		b := append([]byte(nil), x[toyStride:toyStride+512]...)
		be.PutUint32(b[216:], bits|0x10)
		checksumSector(b, 224)
		m := methodSet(method)
		g, p, e := (Driver{methods: m}).decodeSB(b, int64(len(x)), secondary)
		if e != nil || !p.Matched {
			t.Fatal(p, e)
		}
		if p.Unsupported != "" {
			return
		}
		if !g.needsRepair || !strings.Contains(p.Reason, "NEEDSREPAIR") || secondary ||
			m != 0 && m != standard && m != journalOnly && m != withoutLog || bits&^uint32(0x3f) != 0 {
			t.Fatal(bits, m, p)
		}
	})
}
