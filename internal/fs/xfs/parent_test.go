package xfs

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func parentSBImage() []byte {
	b := secondaries()
	copy(b[:512], b[toyStride:toyStride+512])
	for i := 0; i < 4; i++ {
		h := b[i*toyStride : i*toyStride+512]
		be.PutUint32(h[212:], 15)
		be.PutUint32(h[216:], 0x81)
		checksumSector(h, 224)
	}
	return b
}

func TestParentGeometry(t *testing.T) {
	image := parentSBImage()
	d := Driver{methods: currentOnly}
	ctx := t.Context()
	probe := func(x []byte, want bool, gaps ...f.Span) {
		t.Helper()
		v, _ := testGroups(t, x, gaps...)
		p, e := d.Probe(ctx, v)
		if e != nil || !p.Matched || (p.Unsupported == "") != want {
			t.Fatal(want, p, e)
		}
		if want && !strings.Contains(p.Reason, "parent pointers") {
			t.Error(p)
		}
	}
	probe(image, true)
	probe(image, true, f.Span{Offset: toyStride + 224, Length: 1})
	probe(image, false, f.Span{Offset: toyStride + 224, Length: 1}, f.Span{Offset: 2*toyStride + 224, Length: 1})
	for _, pos := range []int{32, 63, 176, 212, 219, 223} {
		x := bytes.Clone(image)
		b := x[toyStride : toyStride+512]
		b[pos] ^= 1
		checksumSector(b, 224)
		probe(x, false)
	}
	v, _ := testGroups(t, image)
	p, e := d.Probe(ctx, v)
	if e != nil {
		t.Fatal(e)
	}
	h := image[3*toyStride : 3*toyStride+512]
	h[219] ^= 0x80
	checksumSector(h, 224)
	if _, err := d.Open(ctx, v, p); !errors.Is(err, f.ErrCorrupt) {
		t.Fatal(err)
	}
	for _, method := range []methodSet{0, standard, journalOnly, withoutLog, linkTargets | userAttributes, userAttributes | currentOnly, linkTargets | currentOnly, physicalInodes, released} {
		cfg := Driver{methods: method}
		if _, p, e := cfg.decodeSB(image[:512], int64(len(image)), false); e != nil || p.Unsupported == "" {
			t.Fatal(method, p, e)
		}
	}
}

func TestParentExactNames(t *testing.T) {
	p := parentSet{}
	value := make([]byte, 12)
	key := []byte{0xff, 'a'}
	be.PutUint64(value, 11)
	if e := p.add(key, value); e != nil {
		t.Fatal(e)
	}
	e1 := parentEdge{parentKey{11, string(key)}, 0, true}
	if !p.matches(e1) || p.matches(parentEdge{parentKey{11, "a"}, 0, true}) {
		t.Fatal(p)
	}
	// A real zero generation is possible. Absence is distinct from zero.
	if p.matches(parentEdge{parentKey{12, string(key)}, 0, true}) {
		t.Fatal("absent parent")
	}
	for _, x := range [][]byte{nil, []byte("."), []byte(".."), []byte("a/b"), []byte("a\x00"), bytes.Repeat([]byte{'a'}, 256)} {
		if e := p.add(x, value); !errors.Is(e, f.ErrCorrupt) {
			t.Fatal(x, e)
		}
	}
	be.PutUint32(value[8:], 9)
	if p.add(key, value) == nil {
		t.Fatal("same parent with two generations")
	}
	be.PutUint64(value, 12)
	if err := p.add(key, value); err != nil {
		t.Fatal(err)
	}
	if !p.matches(parentEdge{parentKey{12, string(key)}, 9, true}) || p.matches(parentEdge{parentKey{12, string(key)}, 9, false}) {
		t.Fatal(p)
	}
}

func TestParentPrivate(t *testing.T) {
	b := []byte{0, 36, 2, 0, 1, 12, 8, 'a', 0, 0, 0, 0, 0, 0, 0, 9, 0, 0, 0, 7,
		1, 12, 0, 'a', 0, 0, 0, 0, 0, 0, 0, 9, 0, 0, 0, 7}
	d := disk{m: f.Member{ID: "vol", Size: 1024}}
	a := attributeFork{format: local, start: 128, raw: b}
	v, e := d.shortUser(a)
	if e != nil || len(v) != 1 || v[0].name != "xattr.user.a" || len(v[0].runs) != 1 || v[0].runs[0].Physical != 152 {
		t.Fatal(v, e)
	}
	for i := 0; i < len(b); i++ {
		cut := a
		cut.raw = b[:i]
		if v, e := d.shortUser(cut); e == nil || len(v) != 0 {
			t.Fatal(i, v, e)
		}
	}
	c, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e = d.readParents(c, inode{}); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}

func FuzzParentRecords(fz *testing.F) {
	fz.Add([]byte{0, 20, 1, 0, 1, 12, 8, 'a', 0, 0, 0, 0, 0, 0, 0, 9, 0, 0, 0, 7})
	fz.Add([]byte{0, 4, 0, 0})
	fz.Fuzz(func(t *testing.T, b []byte) {
		if len(b) > 2048 {
			return
		}
		d := disk{m: f.Member{ID: "data", Size: 4096}}
		a := attributeFork{format: local, start: 512, raw: b}
		z, e := d.shortAttributes(a)
		u, err := d.shortUser(a)
		if e != nil {
			if err == nil || len(u) != 0 {
				t.Fatal(e, err, u)
			}
			return
		}
		allowed := map[int64]int{}
		seen := parentSet{}
		for _, r := range z {
			if r.offset < 512 || r.offset+int64(len(r.value)) > 512+int64(len(b)) {
				t.Fatal(r)
			}
			switch r.flags {
			case 0:
				allowed[r.offset] = len(r.value)
			case 8:
				if seen.add(r.name, r.value) == nil && len(r.value) != 12 {
					t.Fatal("wrong parent width")
				}
			}
		}
		for _, x := range u {
			for _, run := range x.runs {
				if run.Length <= 0 || run.Length != int64(allowed[run.Physical]) {
					t.Fatal("unexpected user range")
				}
			}
		}
	})
}
