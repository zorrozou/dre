package ext4

import (
	"bytes"
	"context"
	"errors"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type editSample struct {
	v     inode
	pages map[int64][]byte
	unit  int64
}

func twoLevels(unit int64, n int) editSample {
	v, _ := editLeafFixture(int(unit), 3*n, 2)
	le.PutUint16(v.bytes[46:], 2)
	le.PutUint32(v.bytes[28:], uint32(int64(4*n+1)*(unit/512)))
	sample := editSample{v, make(map[int64][]byte), unit}
	for i := 0; i <= n; i++ {
		b := make([]byte, unit)
		le.PutUint16(b, 0xf30a)
		le.PutUint16(b[4:], uint16((unit-12)/12))
		if i == 0 {
			le.PutUint16(b[6:], 1)
			le.PutUint16(b[2:], uint16(n))
			for j := 0; j < n; j++ {
				pos := 12 + 12*j
				le.PutUint32(b[pos:], uint32(3*j))
				le.PutUint32(b[pos+4:], uint32(302+j))
			}
		} else {
			le.PutUint16(b[2:], 3)
			for j := 0; j < 3; j++ {
				pos := 12 + 12*j
				block := 3*(i-1) + j
				le.PutUint32(b[pos:], uint32(block))
				le.PutUint16(b[pos+4:], 1)
				le.PutUint32(b[pos+8:], uint32(800+2*block))
			}
		}
		sealEditLeaf(v, b)
		sample.pages[int64(i+301)] = b
	}
	return sample
}

func (s editSample) observe(ctx context.Context) (editTree, error) {
	return readEditTree(ctx, s.v, s.unit, 4096, func(page int64) ([]byte, uint64, error) {
		b, ok := s.pages[page]
		if !ok {
			return nil, 0, f.ErrGap
		}
		return b, 5, nil
	})
}

func TestOpenTreeBounds(t *testing.T) {
	for unit := int64(1024); unit <= 65536; unit *= 2 {
		for _, n := range []int{2, 8, maxEditPages - 1, maxEditPages} {
			s := twoLevels(unit, n)
			got, e := s.observe(t.Context())
			if n == maxEditPages {
				if e == nil || len(got.nodes) != 0 {
					t.Fatal("node limit")
				}
				continue
			}
			if e != nil || len(got.nodes) != n+1 || len(got.runs) != 3*n || got.tailOrder != 5 {
				t.Fatal(unit, n, e)
			}
			for i, r := range got.runs {
				if r != (editRun{int64(i), int64(800 + 2*i), 1}) {
					t.Fatal(i, r)
				}
			}
			for page := range s.pages {
				raw := s.pages[page]
				delete(s.pages, page)
				if x, e := s.observe(t.Context()); !errors.Is(e, f.ErrGap) || len(x.runs) > 0 {
					t.Fatal("absent", page)
				}
				s.pages[page] = raw[:unit-1]
				if _, e := s.observe(t.Context()); e == nil {
					t.Fatal("short", page)
				}
				s.pages[page] = raw
				raw[unit-7] ^= 1
				if _, e := s.observe(t.Context()); e == nil {
					t.Fatal("checksum", page)
				}
				raw[unit-7] ^= 1
			}
		}
	}
	s := twoLevels(4096, 2)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := s.observe(ctx); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	for i, mutate := range []func(editSample){
		func(s editSample) { le.PutUint32(s.pages[301][16:], 301) },
		func(s editSample) { le.PutUint32(s.pages[301][28:], 302) },
		func(s editSample) { le.PutUint32(s.pages[301][24:], 4) },
		func(s editSample) { le.PutUint16(s.pages[301][22:], 4) },
		func(s editSample) { le.PutUint16(s.pages[301][6:], 3) },
		func(s editSample) { le.PutUint32(s.pages[302][20:], 303) },
		func(s editSample) { le.PutUint32(s.pages[303][20:], 301) },
		func(s editSample) { le.PutUint32(s.pages[303][20:], 800) },
		func(s editSample) { le.PutUint16(s.pages[303][16:], 32769) },
		func(s editSample) { le.PutUint16(s.pages[303][2:], 2) },
		func(s editSample) { le.PutUint32(s.pages[302][8:], 99) },
		func(s editSample) { le.PutUint16(s.v.bytes[46:], 3) },
		func(s editSample) { s.v.bytes[28] ^= 1 },
	} {
		x := twoLevels(1024, 2)
		mutate(x)
		for _, b := range x.pages {
			sealEditLeaf(x.v, b)
		}
		if tree, e := x.observe(t.Context()); e == nil || len(tree.nodes)+len(tree.runs) != 0 {
			t.Fatal(i, e)
		}
	}
}

func TestOpenTreeUpdates(t *testing.T) {
	s := twoLevels(1024, 2)
	a, e := s.observe(t.Context())
	if e != nil {
		t.Fatal(e)
	}
	b := a
	b.tailOrder = 6
	b.runs = append(b.runs, editRun{6, 950, 1})
	if a.followedBy(b, 6, 7, 6, true) != nil || b.followedBy(a, 7, 6, 5, true) != nil || a.followedBy(a, 6, 6, 5, false) != nil {
		t.Fatal("prefix")
	}
	if a.followedBy(b, 6, 7, 5, true) == nil || a.followedBy(b, 6, 7, 6, false) == nil || a.followedBy(b, 6, 6, 6, true) == nil {
		t.Fatal("out of order")
	}
	b.nodes = append([]editNode(nil), b.nodes...)
	b.nodes[1].block++
	if a.followedBy(b, 6, 7, 6, true) == nil {
		t.Fatal("moved leaf")
	}
}

func FuzzOpenExtentTree(fz *testing.F) {
	fz.Add(byte(0), uint16(16), uint32(301))
	fz.Add(byte(1), uint16(20), uint32(303))
	fz.Add(byte(2), uint16(20), uint32(800))
	fz.Add(byte(2), uint16(200), uint32(0))
	seed := twoLevels(1024, 2)
	fz.Fuzz(func(t *testing.T, id byte, at uint16, value uint32) {
		s := editSample{seed.v, make(map[int64][]byte), seed.unit}
		for k, b := range seed.pages {
			s.pages[k] = b
		}
		page := int64(301 + int(id%3))
		b := bytes.Clone(s.pages[page])
		le.PutUint32(b[int(at)%(len(b)-3):], value)
		sealEditLeaf(s.v, b)
		s.pages[page] = b
		tree, e := s.observe(t.Context())
		if e != nil {
			if len(tree.runs)+len(tree.nodes) != 0 {
				t.Fatal("failed tree returned a mapping")
			}
			return
		}
		var used [4096]bool
		for _, n := range tree.nodes {
			if used[n.block] {
				t.Fatal("repeated node")
			}
			used[n.block] = true
		}
		var end int64
		for _, r := range tree.runs {
			if r.logical != end || r.count < 1 || r.start <= 0 || r.start > 4096-r.count {
				t.Fatal(r)
			}
			for b := r.start; b < r.start+r.count; b++ {
				if used[b] {
					t.Fatal("aliased block")
				}
				used[b] = true
			}
			end += r.count
		}
		if end != 6 || len(tree.nodes) != 3 {
			t.Fatal(end, tree.nodes)
		}
	})
}
