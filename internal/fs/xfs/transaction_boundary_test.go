package xfs

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"testing"
)

// Encode a full first-cycle log record. Restore the cycle words through
// logFrame so both the CRC and the boundary of the last operation matter.
func boundaryFrame(t *testing.T, d *disk, index int, ops []logOperation, pad []byte) logFrame {
	t.Helper()
	sector := uint32(72 + index*64)
	h := make([]byte, 512)
	put := binary.BigEndian.PutUint32
	for off, v := range map[int]uint32{0: 0xfeedbabe, 4: 1, 8: 2, 12: 32256, 16: 1, 20: sector, 36: sector - 64, 40: uint32(len(ops)), 300: 1, 320: 32768} {
		put(h[off:], v)
	}
	copy(h[304:], d.uuid)
	b := make([]byte, 32256)
	n := 0
	for _, op := range ops {
		put(b[n:], 42)
		put(b[n+4:], uint32(len(op.data)))
		b[n+8], b[n+9] = 0x69, op.flags
		n += 12
		n += copy(b[n:], op.data)
	}
	if pad != nil && len(b)-n != len(pad) {
		t.Fatal(n, len(pad))
	}
	copy(b[n:], pad)
	for off, j := 0, 44; off < len(b); off, j = off+512, j+4 {
		copy(h[j:j+4], b[off:off+4])
		put(b[off:], 1)
	}
	le.PutUint32(h[32:], crc32.Update(crc32.Checksum(h[:328], table), table, b))
	frame, e := d.logFrame(h, b, sector)
	if e != nil {
		t.Fatal(e)
	}
	return frame
}

func TestLogHeaderRemainder(t *testing.T) {
	ctx := context.Background()
	d := &disk{geometry: geometry{uuid: bytes.Repeat([]byte{0x32}, 16)}}
	// A split region ends in the middle record. A separate complete
	// region follows it, before a final record with more data and commit.
	frames := func(pad []byte) []logFrame {
		head := make([]byte, 16)
		copy(head, "NART")
		le.PutUint32(head[8:], 42)
		le.PutUint32(head[12:], 4)
		first := []logOperation{{txStart, nil}, {0, head}, {0, []byte{0x3c, 0x12, 4, 0}}, {txMore, bytes.Repeat([]byte{1}, 32188)}}
		middle := []logOperation{{txPrevious | txEnd, bytes.Repeat([]byte{2}, 128)}, {0, bytes.Repeat([]byte{3}, 32256-128-24-len(pad))}}
		last := []logOperation{{0, bytes.Repeat([]byte{4}, 24)}, {txCommit, nil}}
		return []logFrame{boundaryFrame(t, d, 0, first, []byte{}), boundaryFrame(t, d, 1, middle, pad), boundaryFrame(t, d, 2, last, nil)}
	}
	fake := []byte{0, 0, 0, 42, 0, 0, 0, 0, 0x69, txCommit, 0, 0}
	pads := [][]byte{{}, make([]byte, 4), make([]byte, 8), make([]byte, 12), fake}
	for _, p := range pads {
		seq := frames(p)
		got, e := feedLogFrames(ctx, d, seq)
		if e != nil || got.lsn != seq[0].lsn || len(got.buffers) != 1 || len(got.buffers[0]) != 4 {
			t.Fatal(len(p), e)
		}
		actual := got.buffers[0]
		want := append(bytes.Repeat([]byte{1}, 32188), bytes.Repeat([]byte{2}, 128)...)
		if !bytes.Equal(actual[1], want) || !bytes.Equal(actual[2], bytes.Repeat([]byte{3}, 32104-len(p))) || !bytes.Equal(actual[3], bytes.Repeat([]byte{4}, 24)) {
			t.Fatal("unexpected body", len(p))
		}
	}
	reject := []func([]logFrame) []logFrame{
		func(s []logFrame) []logFrame { return frames(make([]byte, 16)) },
		func(s []logFrame) []logFrame { return s[:2] },
		func(s []logFrame) []logFrame { return s[1:] },
		func(s []logFrame) []logFrame { return []logFrame{s[0], s[2], s[1]} },
		func(s []logFrame) []logFrame { s[2].tx++; return s },
		func(s []logFrame) []logFrame { s[1].previous++; return s },
		func(s []logFrame) []logFrame { s[1].used -= 512; return s },
		func(s []logFrame) []logFrame { s[2].lsn += 1 << 32; return s },
		func(s []logFrame) []logFrame {
			s[1].ops[1].flags = txMore
			s[2].ops[0].flags = txPrevious | txEnd
			return s
		},
		func(s []logFrame) []logFrame { s[2].ops[0].flags = txPrevious | txEnd; return s },
		func(s []logFrame) []logFrame { s[2].ops[0].data = nil; return s },
		func(s []logFrame) []logFrame { s[1].ops[1].data = nil; return s },
		func(s []logFrame) []logFrame { s[2].ops[1].flags = 0; return s },
		func(s []logFrame) []logFrame { s[0].ops[1].data[12]++; return s },
	}
	for i, change := range reject {
		r, e := feedLogFrames(ctx, d, change(frames(fake)))
		if e == nil || len(r.buffers) != 0 || len(r.inodes) != 0 || r.lsn != 0 {
			t.Fatal("accepted damaged chain", i, e)
		}
	}
	fmt.Println("XF07q frames", len(pads), len(reject))
}
