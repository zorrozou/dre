package ntfs

import (
	"context"
	"errors"
	"slices"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func testVolumeLinks(base bool, n int) (record, []listEntry) {
	root := record{number: 6, seq: 7, flags: 1, attrs: []attribute{
		{kind: 0x10}, {kind: attrList, instance: 3}, {kind: filename, instance: 2},
	}}
	owner := ref{6, 7}
	entries := []listEntry{{kind: 0x10, segment: owner}, {kind: filename, instance: 2, segment: owner}}
	var start uint64
	if base {
		root.attrs = append(root.attrs, attribute{kind: dataAttr, nonresident: true, instance: 1})
		entries = append(entries, listEntry{kind: dataAttr, instance: 1, segment: owner})
		start++
	}
	for i := 0; i < n; i++ {
		entries = append(entries, listEntry{kind: dataAttr, start: start, segment: ref{uint64(i + 48), 9}})
		start += 2
	}
	return root, entries
}

func TestVolumeBitmapLinks(t *testing.T) {
	for _, base := range []bool{false, true} {
		for _, n := range []int{0, 1, maxTableExtensions, maxTableExtensions + 1} {
			r, x := testVolumeLinks(base, n)
			got, e := volumeEntries(r, x, 150)
			if n == 0 || n > maxTableExtensions {
				if !errors.Is(e, f.ErrCorrupt) || len(got) != 0 {
					t.Fatal(n, base, e)
				}
			} else if e != nil || !slices.Equal(got, x[2:]) {
				t.Fatal(n, base, e)
			}
		}
	}
	d := &disk{}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if b, err := d.linkedVolume(ctx, record{}); b != nil || !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestVolumeBitmapReserved(t *testing.T) {
	d := &disk{geometry: geometry{mft: 4096, mirror: 8192, recordSize: 1024, cluster: 4096, limit: 1 << 22}}
	span := func(p int64) f.Run { return f.Run{Span: f.Span{Length: 4096}, Physical: p, State: f.Data} }
	d.volumeMap = &volumeBitmap{
		root: record{number: 6, flags: 1, attrs: []attribute{
			{kind: dataAttr, nonresident: true, size: 4123, joined: []f.Run{span(32768), span(16384)}},
		}},
		listRuns: []f.Run{span(24576)},
	}
	if err := d.reserveSystem(t.Context()); err != nil {
		t.Fatal(err)
	}
	d.system.normalize()
	for _, at := range []int64{32768, 16384, 24576} {
		if d.system.contains(at-1) || !d.system.contains(at+4095) || d.system.contains(at+4096) {
			t.Fatalf("allocation at %d", at)
		}
		for _, kind := range []uint32{attrList, dataAttr} {
			for _, flags := range []uint16{0, 1} {
				why, e := d.clusterIssue(t.Context(), record{flags: flags}, kind, at)
				if e != nil || why != metadataConflict {
					t.Fatal(kind, flags, why, e)
				}
			}
		}
	}
}

func FuzzVolumeEntries(t *testing.F) {
	for i := byte(0); i < 24; i++ {
		t.Add(i, uint16(0), i%2 == 0)
	}
	t.Fuzz(func(t *testing.T, mode byte, delta uint16, base bool) {
		r, x := testVolumeLinks(base, 3)
		j := len(x) - 1
		d := delta | 1
		count := int64(100)
		op := mode % 24
		switch op {
		case 0:
		case 1:
			r.number ^= uint64(d)
		case 2:
			r.flags ^= d
		case 3:
			r.seq ^= d
		case 4:
			r.base = uint64(d)
		case 5:
			r.attrs[1].name = "named"
		case 6:
			r.attrs[1].flags = d
		case 7:
			r.attrs[2].instance = r.attrs[0].instance
		case 8:
			r.attrs[0].nonresident = true
		case 9:
			r.attrs[2].initialized = int64(d)
		case 10:
			r.attrs = r.attrs[:2]
		case 11:
			x[j].segment.seq = 0
		case 12:
			x[j].segment.index = uint64(count)
		case 13:
			x[j].segment.index = x[j-1].segment.index
		case 14:
			x[j].start = x[j-1].start
		case 15:
			x[j].name = "named"
		case 16:
			x[j].kind = bitmapAttr
		case 17:
			x[0].instance ^= d
		case 18:
			x[1].segment.seq ^= d
		case 19:
			x[2].start = uint64(d)
		case 20:
			x = append(x[:1], x[2:]...)
		case 21:
			x[0], x[1] = x[1], x[0]
		case 22:
			count = 1<<24 + int64(d)
		case 23:
			x[j].segment.index = uint64(delta % 16)
		}
		got, err := volumeEntries(r, x, count)
		if op == 0 {
			if err != nil || !slices.Equal(got, x[2:]) {
				t.Fatal(err, got)
			}
		} else if !errors.Is(err, f.ErrCorrupt) || got != nil {
			t.Fatal(op, base, err, got)
		}
	})
}
