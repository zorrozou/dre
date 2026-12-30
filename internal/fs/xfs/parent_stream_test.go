package xfs

import (
	"bytes"
	"slices"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestParentStreamMethods(t *testing.T) {
	image := parentSBImage()
	for _, extra := range []byte{0, 0x40} {
		main := bytes.Clone(image[:512])
		main[219] |= extra
		checksumSector(main, 224)
		for m := methodSet(0); m < 4096; m++ {
			d := Driver{methods: m}
			_, p, e := d.decodeSB(main, int64(len(image)), false)
			want := m == currentOnly || m == linkTargets || m == userAttributes
			if e != nil || (p.Unsupported == "") != want {
				t.Fatal(extra, m, p, e)
			}
			if !want {
				continue
			}
			for _, cfg := range []Driver{{methods: m, backup: true}, {methods: m, truncated: true}, {methods: m, surviving: true}} {
				if _, p, e := cfg.decodeSB(main, int64(len(image)), false); e != nil || p.Unsupported == "" {
					t.Fatal(extra, cfg, p, e)
				}
			}
		}
	}
}

func TestParentStreamLinks(t *testing.T) {
	a, b := parentKey{7, "name"}, parentKey{9, "name"}
	edges := []parentEdge{{a, 31, true}, {b, 39, true}}
	set := parentSet{a: 31, b: 39}
	in := inode{number: 101, links: 2}
	links := []f.Link{{Parent: "7", Visibility: f.Visible, Proven: true}, {Parent: "9", Visibility: f.Visible, Proven: true}}
	check := func(rows []parentEdge, records parentSet, ok bool, first, second bool) {
		t.Helper()
		s := scanner{parentEdges: map[uint64][]parentEdge{101: rows}}
		out := f.Object{Links: slices.Clone(links)}
		s.applyParentLinks(in, &out, records, ok)
		if out.Links[0].Proven != first || out.Links[1].Proven != second ||
			len(out.Evidence) != 1 || (out.Evidence[0].Result == "corroborated") != (first && second) {
			t.Fatal(out)
		}
	}
	check(edges, set, true, true, true)
	check(edges, set, false, false, false)
	check(edges[:1], set, true, false, false)
	check(edges, parentSet{a: 31}, true, false, false)
	check(edges, parentSet{a: 31, b: 40}, true, true, false)
	check(edges, parentSet{a: 31, {9, "Name"}: 39}, true, true, false)
	edges[0].trusted = false
	check(edges, set, true, false, true)
	links[1].Proven = false
	check(edges, set, true, false, false)
}

func FuzzParentStreamRecords(fz *testing.F) {
	seed := []byte{0, 36, 2, 0, 1, 12, 8, 'q', 0, 0, 0, 0, 0, 0, 0, 9, 0, 0, 0, 7,
		1, 12, 0, 'q', 0, 0, 0, 0, 0, 0, 0, 9, 0, 0, 0, 7}
	fz.Add(seed)
	fz.Add([]byte{0, 4, 0, 0})
	fz.Add([]byte{})
	fz.Fuzz(func(t *testing.T, b []byte) {
		if len(b) > 2048 {
			return
		}
		d := disk{m: f.Member{ID: "data", Size: 4096}}
		a := attributeFork{format: local, start: 512, raw: b}
		set := parentSet{}
		out, err := d.shortValues(a, set)
		if err != nil {
			if len(out) != 0 {
				t.Fatal("unvalidated values")
			}
			return
		}
		rows, e := d.shortAttributes(a)
		if e != nil {
			t.Fatal(e)
		}
		var n, k int
		for _, entry := range rows {
			switch entry.flags {
			case 8:
				k++
				if len(entry.value) != 12 || !set.matches(parentEdge{parentKey{u64(entry.value, 0), string(entry.name)}, u32(entry.value, 8), true}) {
					t.Fatal("parent")
				}
			case 0:
				if n >= len(out) {
					t.Fatal("lost value")
				}
				value := out[n]
				n++
				if value.name != userStream(entry.name) || value.size != int64(len(entry.value)) {
					t.Fatal(value)
				}
				if value.size == 0 {
					if len(value.runs) != 0 {
						t.Fatal(value)
					}
				} else if len(value.runs) != 1 || value.runs[0].State != f.Data || value.runs[0].Physical != entry.offset || value.runs[0].Length != value.size {
					t.Fatal(value)
				}
			}
		}
		if k != len(set) || n != len(out) {
			t.Fatal(k, n, len(set), len(out))
		}
	})
}
