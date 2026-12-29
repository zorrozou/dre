package ext4

import (
	"bytes"
	"testing"
)

func sampleInlineRevision(size int, counter uint32) inode {
	b := make([]byte, 256)
	le.PutUint32(b[4:], uint32(size))
	le.PutUint32(b[16:], counter+10)
	le.PutUint32(b[36:], counter)
	le.PutUint16(b[128:], 32)
	le.PutUint32(b[160:], 0xea020000)
	b[164], b[165] = 4, 7
	copy(b[180:], "data")
	for i := 0; i < min(60, size); i++ {
		b[40+i] = byte(counter)
	}
	if size > 60 {
		n := size - 60
		pos := 256 - ((n + 3) &^ 3)
		le.PutUint16(b[166:], uint16(pos-164))
		le.PutUint32(b[172:], uint32(n))
		for i := 0; i < n; i++ {
			b[pos+i] = byte(counter)
		}
	}
	return inode{num: 15, size: int64(size), kind: modeFile, flags: inlineFlag, gen: 7, bytes: b}
}

func TestInlineRevisionChain(t *testing.T) {
	first := sampleInlineRevision(39, 1)
	rewrite := sampleInlineRevision(39, 2)
	end := sampleInlineRevision(81, 3)
	live, now := first, end
	live.links = 1
	now.dtime = 57
	o := closedOrphan{last: end, release: 0, latest: 1, unlink: 6}
	for i, v := range []inode{end, end, rewrite, rewrite, first, first} {
		if !o.observe(now, v, i+1) {
			t.Fatal("refused record", i)
		}
	}
	if o.edits != 2 || !o.confirmEdits(live, now) {
		t.Fatal("unproven edits", o.edits)
	}
	for rank, n := range []uint64{3, 3, 2, 2, 1, 1} {
		if got := changeCounter(o.atOrder(rank + 1).bytes); got != n {
			t.Fatal(rank, got)
		}
	}
	if o.observe(now, first, 6) || o.observe(now, first, maxCloseWindow) {
		t.Fatal("invalid rank")
	}
	wrong := now
	wrong.bytes = bytes.Clone(now.bytes)
	wrong.bytes[241] ^= 1
	if o.confirmEdits(live, wrong) {
		t.Fatal("mismatched released value")
	}
	wrong = live
	wrong.bytes = bytes.Clone(live.bytes)
	wrong.bytes[36]++
	if o.confirmEdits(wrong, now) {
		t.Fatal("unmatched first counter")
	}
	for _, at := range []int{0, 2, 24, 28, 36, 104, 116, 118, 120, 128, 144, 152, 156, 160, 164, 165, 166, 168, 172, 180, 184} {
		bad := end
		bad.bytes = bytes.Clone(end.bytes)
		bad.bytes[at] ^= 1
		if inlineProgress(rewrite, bad) {
			t.Fatal("accepted changed field", at)
		}
	}
	for _, n := range []int{0, 80, 128, 159, 160, 187, 252} {
		bad := end
		bad.bytes = bytes.Clone(end.bytes[:n])
		if journalInline(bad) {
			t.Fatal("incomplete record", n)
		}
	}
	for _, i := range []uint32{0, 2, 4, 0xffffffff} {
		if inlineProgress(rewrite, sampleInlineRevision(81, i)) {
			t.Fatal("counter", i)
		}
	}
	if inlineProgress(rewrite, rewrite) || inlineProgress(live, rewrite) || inlineProgress(rewrite, now) {
		t.Fatal("invalid transition")
	}
}

func TestInlineClockOrder(t *testing.T) {
	left, right := make([]byte, 160), make([]byte, 160)
	le.PutUint32(left[16:], 0x7fffffff)
	le.PutUint32(right[16:], 0x80000000)
	if newerModTime(left, right) {
		t.Fatal("backwards second")
	}
	le.PutUint32(right[136:], 1)
	if !newerModTime(left, right) {
		t.Fatal("next epoch")
	}
	copy(left, right)
	if newerModTime(left, right) {
		t.Fatal("no progress")
	}
	le.PutUint32(right[136:], 1+4*999999999)
	if !newerModTime(left, right) {
		t.Fatal("valid fraction")
	}
	le.PutUint32(right[136:], 1+4*1000000000)
	if newerModTime(left, right) {
		t.Fatal("invalid fraction")
	}
}
