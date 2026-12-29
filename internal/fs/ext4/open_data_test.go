package ext4

import (
	"bytes"
	"context"
	"errors"
	"testing"
)

func sampleOpenExtent(n int64, counter uint32) inode {
	b := make([]byte, 256)
	le.PutUint16(b[128:], 32)
	le.PutUint32(b[4:], uint32(n))
	le.PutUint32(b[16:], counter+30)
	le.PutUint32(b[36:], counter)
	le.PutUint16(b[40:], 0xf30a)
	le.PutUint16(b[44:], 4)
	if n > 0 {
		count := (n-1)/4096 + 1
		le.PutUint32(b[28:], uint32(8*count))
		le.PutUint16(b[42:], 1)
		le.PutUint16(b[56:], uint16(count))
		le.PutUint32(b[60:], 200)
	}
	return inode{num: 15, size: n, kind: modeFile, flags: extentFlag, gen: 7, bytes: b}
}

func TestOpenExtentRevisions(t *testing.T) {
	a, b, c := sampleOpenExtent(12286, 5), sampleOpenExtent(8189, 7), sampleOpenExtent(4092, 9)
	now := sampleOpenExtent(0, 9)
	now.dtime = 50
	live := a
	live.links = 1
	o := closedOrphan{last: c, latest: 2, unlink: 7, release: 1}
	for i, row := range []inode{c, b, b, a} {
		if !o.observe(now, row, []int{2, 4, 5, 7}[i]) {
			t.Fatal("revision", i)
		}
	}
	grouped, decreased := o.groupedChange()
	if o.edits != 2 || !o.confirmEdits(live, now) || !grouped || !decreased {
		t.Fatal("not confirmed")
	}
	for i, want := range []uint64{9, 7, 7, 7, 5, 5} {
		if changeCounter(o.atOrder(i+2).bytes) != want {
			t.Fatal("rank", i)
		}
	}
	d := &disk{}
	d.block, d.bpg, d.blocks = 4096, 32768, 32768
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if !errors.Is(o.verifyOpenBlocks(ctx, d, nil, live, 8), context.Canceled) {
		t.Fatal("missing cancellation")
	}
	if o.observe(now, a, 7) || o.observe(now, a, 1+maxCloseWindow) {
		t.Fatal("rank bounds")
	}
	for i, v := range []inode{sampleOpenExtent(0, 8), sampleOpenExtent(128, 9)} {
		v.dtime = 50
		if o.confirmData(live, v) {
			t.Fatal("wrong terminal", i)
		}
	}
	wrong := sampleOpenExtent(8192, 6)
	if !o.blockProgress(a, wrong) || o.blockProgress(a, sampleOpenExtent(12284, 7)) || o.blockProgress(a, sampleOpenExtent(8189, 8)) || o.blockProgress(a, sampleOpenExtent(12289, 7)) {
		t.Fatal("counter constraint")
	}
	bounced := sampleOpenExtent(12288, 8)
	end := sampleOpenExtent(0, 8)
	end.dtime = 51
	x := closedOrphan{last: bounced, latest: 1, release: 0, unlink: 3}
	for i, r := range []inode{bounced, b, a} {
		if !x.observe(end, r, i+1) {
			t.Fatal("unexpected rejection", i)
		}
	}
	if x.confirmData(live, end) {
		t.Fatal("shrink then extension")
	}
	if _, _, valid := editSpan(sampleOpenExtent(32768*4096, 4), 4096); !valid {
		t.Fatal("maximum written extent")
	}
	for i, bad := range []inode{sampleOpenExtent(32769*4096, 4), sampleOpenExtent(0, 1), {kind: modeFile, flags: extentFlag}} {
		if _, _, valid := editSpan(bad, 4096); valid {
			t.Fatal("shape", i)
		}
	}
	for _, idx := range []int{28, 40, 42, 44, 46, 48, 52, 56, 104, 116, 118} {
		v := a
		v.bytes = bytes.Clone(a.bytes)
		v.bytes[idx] ^= 1
		if _, _, valid := editSpan(v, 4096); valid {
			t.Fatal(idx)
		}
	}
}
