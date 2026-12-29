package xfs

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"
)

func rtHistoryExtent(off, physical, length uint64, unwritten bool) []byte {
	b := make([]byte, 16)
	be.PutUint64(b, off<<9|physical>>43)
	be.PutUint64(b[8:], physical<<21|length)
	if unwritten {
		b[0] |= 0x80
	}
	return b
}

// Replay an observed sequence, independent of when a kernel decides
// to commit its inactivation transactions. The real member starts at 40.
func rtSequence() (*disk, []inode) {
	d := &disk{geometry: geometry{block: 4096, rtGeometry: rtGeometry{rtUnit: 4, rtBlocks: 4096, rtCount: 1024}}, logHead: 0x100000120, rtSpace: ag{spaceOK: true}}
	last := inode{number: 135, birth: 5, gen: 44, lsn: 0x100000111, format: extents}
	linked := inode{number: 135, birth: 5, gen: 43, lsn: 0x100000002, mode: regular, links: 1, realtime: true, format: extents, size: 71047, count: 2}
	linked.body = append(rtHistoryExtent(0, 40, 18, false), rtHistoryExtent(18, 58, 2, true)...)
	unlinked := linked
	unlinked.lsn = 0x10000000c
	unlinked.links = 0
	unlinked.body = bytes.Clone(linked.body)
	short := unlinked
	short.lsn = 0x100000011
	short.size = 0
	short.count = 1
	short.body = rtHistoryExtent(0, 40, 16, false)
	empty := short
	empty.lsn = 0x100000020
	empty.count = 0
	empty.body = nil
	return d, []inode{last, empty, short, unlinked, linked}
}

func TestRTReleaseWitness(t *testing.T) {
	ctx := context.Background()
	d, h := rtSequence()
	for _, idx := range [][]int{{0, 2, 4}, {0, 2, 3, 4}, {0, 1, 3, 4}, {0, 1, 2, 3, 4}} {
		var v []inode
		for _, i := range idx {
			v = append(v, h[i])
		}
		if _, ok := previous(v[0], v); ok {
			t.Fatal("did not exercise additional transition", idx)
		}
		selected, proof, err := d.beforeRelease(ctx, v[0], v)
		if err != nil || proof == nil || proof.Result != "corroborated" || selected.lsn != h[4].lsn || selected.size != 71047 || selected.links != 1 || !bytes.Equal(selected.body, h[4].body) {
			t.Fatal(idx, err, proof, selected)
		}
	}
	d1, h1 := rtSequence()
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, proof, e := d1.beforeRelease(cancelCtx, h1[0], h1); proof != nil || !errors.Is(e, context.Canceled) {
		t.Fatal(proof, e)
	}
}

func TestRTReleaseConflicts(t *testing.T) {
	for k, modify := range []func(*disk, *inode, []inode){
		func(d *disk, n *inode, h []inode) { d.activeTail = 1 },
		func(d *disk, n *inode, h []inode) { d.logHead = n.lsn },
		func(d *disk, n *inode, h []inode) { d.rtSpace.spaceOK = false },
		func(d *disk, n *inode, h []inode) { d.rtUnit = 1 },
		func(d *disk, n *inode, h []inode) { d.v4 = true },
		func(d *disk, n *inode, h []inode) { n.gen++ },
		func(d *disk, n *inode, h []inode) { n.number++ },
		func(d *disk, n *inode, h []inode) { n.birth++ },
		func(d *disk, n *inode, h []inode) { n.links++ },
		func(d *disk, n *inode, h []inode) { n.mode = regular },
		func(d *disk, n *inode, h []inode) { n.size++ },
		func(d *disk, n *inode, h []inode) { h[0].count++ },
		func(d *disk, n *inode, h []inode) { h[0].lsn-- },
		func(d *disk, n *inode, h []inode) { h[1].lsn = h[2].lsn },
		func(d *disk, n *inode, h []inode) { h[1].links++ },
		func(d *disk, n *inode, h []inode) { h[2].birth++ },
		func(d *disk, n *inode, h []inode) { h[2].gen++ },
		func(d *disk, n *inode, h []inode) { h[2].number++ },
		func(d *disk, n *inode, h []inode) { h[2].format = btree },
		func(d *disk, n *inode, h []inode) { h[2].body = nil },
		func(d *disk, n *inode, h []inode) { h[2].count = 1<<60 + 1 },
		func(d *disk, n *inode, h []inode) { h[2].realtime = false },
		func(d *disk, n *inode, h []inode) { h[2].body = rtHistoryExtent(4, 44, 12, false) },
		func(d *disk, n *inode, h []inode) { h[2].body = rtHistoryExtent(0, 48, 16, false) },
		func(d *disk, n *inode, h []inode) { h[2].body = rtHistoryExtent(0, 40, 20, false) },
		func(d *disk, n *inode, h []inode) { h[2].body = rtHistoryExtent(0, 40, 15, false) },
		func(d *disk, n *inode, h []inode) { h[2].body = rtHistoryExtent(0, 40, 16, true) },
		func(d *disk, n *inode, h []inode) { h[2].size = 71047 },
		func(d *disk, n *inode, h []inode) { h[3].size-- },
		func(d *disk, n *inode, h []inode) { h[3].body[7]++ },
		func(d *disk, n *inode, h []inode) { h[3].body = nil },
		func(d *disk, n *inode, h []inode) { h[4].links = 0 },
		func(d *disk, n *inode, h []inode) { h[4].size = 1 },
		func(d *disk, n *inode, h []inode) { h[4].body[0] |= 0x80; h[3].body[0] |= 0x80 },
		func(d *disk, n *inode, h []inode) { h[4].body = rtHistoryExtent(0, 40, 16, false) },
		func(d *disk, n *inode, h []inode) { h[4].lsn = h[3].lsn },
		func(d *disk, n *inode, h []inode) { h[1], h[2] = h[2], h[1]; h[1].lsn, h[2].lsn = h[2].lsn, h[1].lsn },
	} {
		d, h := rtSequence()
		n := h[0]
		modify(d, &n, h)
		if _, e, err := d.beforeRelease(context.Background(), n, h); err != nil || e != nil {
			t.Fatal(k, e, err)
		}
	}
}

// Independent comparison of per-block locations and written states.
func FuzzRTReleasePrefix(f *testing.F) {
	f.Add(uint8(3), uint8(4), uint8(5), uint8(6), uint8(0))
	f.Add(uint8(0), uint8(4), uint8(0), uint8(3), uint8(1))
	f.Fuzz(func(t *testing.T, a, b, c, d, flags uint8) {
		type point struct {
			x, y      int64
			unwritten bool
		}
		expand := func(v []extent) []point {
			var p []point
			for _, r := range v {
				for i := int64(0); i < r.length; i++ {
					p = append(p, point{r.logical + i, r.physical + i, r.unwritten})
				}
			}
			return p
		}
		// Different physical starts ensure that moving an extent boundary
		// cannot describe the same bytes in this independent oracle.
		original := []extent{{0, 2, int64(a%12) + 1, false}, {16, 30, int64(b%12) + 1, true}}
		later := []extent{{0, 2 + int64(flags>>7), int64(c%12) + 1, flags&1 != 0}, {16, 30, int64(d%12) + 1, flags&2 == 0}}
		later = later[:(flags>>2)%3]
		x, y := expand(original), expand(later)
		want := len(y) > 0 && len(y) < len(x) && slices.Equal(y, x[:len(y)])
		if strictExtentPrefix(original, later) != want {
			t.Fatal(x, y)
		}
	})
}
