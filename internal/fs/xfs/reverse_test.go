package xfs

import (
	"bytes"
	"context"
	"errors"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
	"hash/crc32"
	"math"
	"testing"
)

func TestReverseMapping(t *testing.T) {
	const b = 1024
	ctx := t.Context()
	build := func(rows []reverseExtent) (*disk, []byte) {
		t.Helper()
		raw := make([]byte, b*128)
		buf := raw[5*b : 6*b]
		copy(buf, "RMB3")
		be.PutUint16(buf[6:], uint16(len(rows)))
		be.PutUint64(buf[8:], math.MaxUint64)
		be.PutUint64(buf[16:], 10)
		for i, x := range rows {
			p := buf[56+24*i:]
			be.PutUint32(p, uint32(x.first))
			be.PutUint32(p[4:], uint32(x.end-x.first))
			be.PutUint64(p[8:], x.owner)
			be.PutUint64(p[16:], x.offset)
		}
		le.PutUint32(buf[52:], crc32.Checksum(buf, table))
		v, e := f.ReaderView("data", "image", bytes.NewReader(raw), 128*b, nil)
		if e != nil {
			t.Fatal(e)
		}
		d := &disk{geometry: geometry{id: "x", block: b, sector: 512, agblocks: 128, blocks: 128, ags: 1, agbits: 7, inobits: 1, inopb: 2, inodeSize: 512, rmap: true, reflink: true, meta: make([]byte, 16), logstart: 80, logblocks: 16}, m: f.Member{ID: "data", View: v, Size: 128 * b}, groups: []ag{{mapRoot: agIndexRoot{5, 1, 1}, spaceOK: true, filesOK: true, system: []region{{0, 8}}}}}
		return d, buf
	}
	good := []reverseExtent{
		{region{0, 2}, staticOwner, 0}, {region{2, 6}, spaceOwner, 0},
		{region{6, 7}, inodeTreeOwner, 0}, {region{7, 8}, refTreeOwner, 0},
		{region{16, 24}, inodeChunkOwner, 0}, {region{24, 25}, stagingOwner, 0},
		{region{25, 26}, 32, treeMap}, {region{26, 28}, 32, attrMap},
		{region{28, 30}, 32, unwrittenMap | 16}, {region{30, 39}, 32, 0},
		{region{30, 32}, 33, 4}, {region{34, 35}, 32, 10}, {region{80, 96}, logOwner, 0},
	}
	d, _ := build(good)
	rows, pages, e := d.reverseMap(ctx, 0)
	if e != nil || len(rows) != len(good) || len(pages) != 1 {
		t.Fatal(e, rows, pages)
	}
	for i, x := range rows {
		if x != good[i] {
			t.Fatal(i, x)
		}
		lo, hi := x.bounds()
		if hi.less(lo) {
			t.Fatal(i, lo, hi)
		}
		text, id := x.label()
		if text == "" || (id == "") != (x.owner >= 1<<63) {
			t.Fatal(i, text, id)
		}
	}
	q := u.Query{Member: "data", Span: f.Span{Offset: 30*b + 17, Length: 11}}
	count := 0
	e = d.reportReverse(ctx, 0, q, q.Span, func(v u.Observation) error {
		count++
		if v.Span != q.Span || v.Owner == "" || v.Kind != u.Used || !v.Confirmed {
			t.Fatal(v)
		}
		return nil
	})
	if e != nil || count != 2 {
		t.Fatal(e, count)
	}
	if e = d.reportReverse(ctx, 0, q, q.Span, func(u.Observation) error { return f.ErrBudget }); !errors.Is(e, f.ErrBudget) {
		t.Fatal(e)
	}
	for name, change := range map[string]func([]reverseExtent){
		"first block":           func(r []reverseExtent) { r[0].first++ },
		"ownerless":             func(r []reverseExtent) { r[1].owner = 0 },
		"wrong page owner":      func(r []reverseExtent) { r[1].owner = inodeTreeOwner },
		"unknown owner":         func(r []reverseExtent) { r[2].owner = ^uint64(1) },
		"metadata offset":       func(r []reverseExtent) { r[2].offset = 1 },
		"log mismatch":          func(r []reverseExtent) { r[12].first++ },
		"missing log":           func(r []reverseExtent) { r[12] = reverseExtent{region{76, 77}, spaceOwner, 0} },
		"out of group":          func(r []reverseExtent) { r[12] = reverseExtent{region{127, 129}, 34, 0} },
		"empty":                 func(r []reverseExtent) { r[6].end = r[6].first },
		"bad inode":             func(r []reverseExtent) { r[7].owner = 2 },
		"attribute overlap":     func(r []reverseExtent) { r[7].end++ },
		"unwritten metadata":    func(r []reverseExtent) { r[7].offset |= unwrittenMap },
		"unwritten btree":       func(r []reverseExtent) { r[8].offset = unwrittenMap | treeMap },
		"btree offset":          func(r []reverseExtent) { r[6].offset++ },
		"overflow":              func(r []reverseExtent) { r[8].offset = ownerOffset },
		"unknown bit":           func(r []reverseExtent) { r[8].offset = 1 << 58 },
		"repeated key":          func(r []reverseExtent) { r[10] = r[9] },
		"backwards":             func(r []reverseExtent) { r[9], r[10] = r[10], r[9] },
		"duplicate file offset": func(r []reverseExtent) { r[11].offset = 8 },
		"unwritten overlap":     func(r []reverseExtent) { r[8].offset = unwrittenMap | 9 },
	} {
		t.Run(name, func(t *testing.T) {
			copyOf := append([]reverseExtent{}, good...)
			change(copyOf)
			d, _ := build(copyOf)
			if rows, _, e := d.reverseMap(ctx, 0); !errors.Is(e, f.ErrCorrupt) || len(rows) != 0 {
				t.Fatal(e, rows)
			}
			var obs []u.Observation
			e := d.reportReverse(ctx, 0, q, q.Span, func(r u.Observation) error { obs = append(obs, r); return nil })
			if e != nil || len(obs) != 1 || obs[0].Kind != u.Unknown || obs[0].Confirmed || obs[0].Owner != "" {
				t.Fatal(e, obs)
			}
		})
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, e = d.reverseMap(cancelled, 0); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	d.reflink = false
	if _, _, e = d.reverseMap(ctx, 0); !errors.Is(e, f.ErrCorrupt) {
		t.Fatal(e)
	}
}
