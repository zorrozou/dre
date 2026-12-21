package content

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

func TestLZChunks(t *testing.T) {
	ctx := t.Context()
	pack := func(data []byte, compressed bool) []byte {
		h := uint16(0x3000 | (len(data) - 1))
		if compressed {
			h |= 0x8000
		}
		return append(binary.LittleEndian.AppendUint16(nil, h), data...)
	}
	repeated := pack([]byte{2, 'X', 0xfc, 0x0f}, true)     // X, then distance 1, length 4095.
	final := pack([]byte{8, 'a', 'b', 'c', 4, 0x20}, true) // abc plus overlapping 7 bytes
	raw := pack(bytes.Repeat([]byte{'y'}, 4096), false)
	stream := bytes.Join([][]byte{raw, repeated, final, make([]byte, 11)}, nil)
	out, pad, err := lznt1(ctx, stream, 3*4096)
	want := bytes.Join([][]byte{bytes.Repeat([]byte{'y'}, 4096), bytes.Repeat([]byte{'X'}, 4096), []byte("abcabcabca")}, nil)
	if err != nil || pad != 11 || !bytes.Equal(out, want) {
		t.Fatal(len(out), pad, err)
	}
	for _, p := range [][]byte{
		{0, 0}, {0xff, 0xff, 0}, {1, 0x10, 2, 3}, {0x12, 0xb0, 0},
		pack([]byte{1, 0, 0}, true), pack([]byte{0}, true), pack([]byte{2, 'a', 0}, true),
		pack([]byte{2, 'a', 0, 0x10}, true), pack([]byte{2, 'a', 0xfd, 0x0f}, true),
		append(bytes.Clone(final), final...), append(bytes.Clone(raw), pack([]byte{1, 0, 0}, true)...),
	} {
		if _, _, err := lznt1(ctx, p, 8192); !errors.Is(err, c.ErrCorrupt) {
			t.Fatal(len(p), err)
		}
	}
	if _, _, err := lznt1(ctx, stream, 8197); !errors.Is(err, c.ErrCorrupt) {
		t.Fatal(err)
	}
	cancelled, stop := context.WithCancel(ctx)
	stop()
	if _, _, err := lznt1(cancelled, stream, 8192); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
func TestLZBitWidth(t *testing.T) {
	for _, test := range []struct{ pos, shift int }{{1, 12}, {16, 12}, {17, 11}, {32, 11}, {33, 10}, {65, 9}, {129, 8}, {257, 7}, {513, 6}, {1025, 5}, {2049, 4}} {
		var in, expected []byte
		for i := 0; i < test.pos; i++ {
			if i%8 == 0 {
				in = append(in, 0)
			}
			in = append(in, byte(i))
			expected = append(expected, byte(i))
		}
		pos := test.pos % 8
		if pos == 0 {
			in = append(in, 0)
		}
		in[len(in)-pos-1] |= 1 << uint(pos)
		in = binary.LittleEndian.AppendUint16(in, uint16((test.pos-1)<<test.shift))
		for i := 0; i < 3; i++ {
			expected = append(expected, byte(i%test.pos))
		}
		got, err := lzChunk(in, nil, 4096)
		if err != nil || !bytes.Equal(got, expected) {
			t.Fatal(test, err, len(got))
		}
	}
}
func FuzzLZNT1(t *testing.F) {
	t.Add([]byte{3, 0xb0, 2, 'X', 0xfc, 0xf})
	t.Add([]byte{1, 0x30, 45, 78})
	t.Fuzz(func(t *testing.T, b []byte) {
		if len(b) > 65536 {
			return
		}
		out, pad, err := lznt1(t.Context(), b, 8192)
		if err == nil && (len(out) > 8192 || len(out) == 0 || pad < 0 || pad >= int64(len(b))) {
			t.Fatalf("out=%d pad=%d", len(out), pad)
		}
	})
}
