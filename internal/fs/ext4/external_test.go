package ext4

import (
	"bytes"
	"testing"

	"github.com/zorrozou/dre/internal/fs/ext4/jbd2"
)

func FuzzExternalTerminal(fz *testing.F) {
	fz.Add(uint8(0), uint16(0), uint16(0), []byte{0})
	fz.Add(uint8(3), uint16(15), uint16(4095), []byte{9})
	fz.Add(uint8(2), uint16(1), uint16(256), []byte{7, 1, 3})
	fz.Fuzz(func(t *testing.T, shift uint8, slot, edit uint16, changeBytes []byte) {
		const block = 4096
		size := 128 << (shift % 5)
		at := int(slot) % (block / size) * size
		now := inode{num: 50, loc: 2*block + int64(at), bytes: bytes.Repeat([]byte{73}, size)}
		ch := change{ref: jbd2.Reference{Target: 2, LogBlock: 113}}
		h := history{external: "wal", index: jbd2.Index{Transactions: []jbd2.Transaction{{Sequence: 5}}}}
		page := bytes.Repeat([]byte{73}, block)
		start := int(edit) % block
		n := copy(page[start:], changeBytes)
		exact := true
		for i := max(at, start); i < min(at+size, start+n); i++ {
			if page[i] != 73 {
				exact = false
			}
		}
		result := h.terminalSlot(now, block, ch, page)
		if (result.Result == "matched") != exact {
			t.Fatal(size, at, start, n, result)
		}
		if h.terminalSlot(now, block, ch, page[:block-1]).Result == "matched" {
			t.Fatal("truncated")
		}
		ch.ref.Target++
		if h.terminalSlot(now, block, ch, page).Result == "matched" {
			t.Fatal("wrong page")
		}
	})
}
