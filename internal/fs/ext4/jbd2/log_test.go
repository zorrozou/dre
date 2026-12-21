package jbd2_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"hash/crc32"
	"testing"

	"github.com/zorrozou/dre/internal/fs/ext4/jbd2"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

const bs = 1024

var order = binary.BigEndian
var uuid = []byte("1234567890abcdef")

func crc(parts ...[]byte) uint32 {
	h := crc32.New(crc32.MakeTable(crc32.Castagnoli))
	for _, b := range parts {
		h.Write(b)
	}
	return ^h.Sum32()
}
func block(kind, id uint32) []byte {
	b := make([]byte, bs)
	order.PutUint32(b, 0xc03b3998)
	order.PutUint32(b[4:], kind)
	order.PutUint32(b[8:], id)
	return b
}

// Invented ring with a transaction crossing the end. The next transaction
// revokes the first metadata block. Build all tags independently of the reader.
func fixture() []byte {
	ring := make([]byte, bs*8)
	put := func(i int, b []byte) { copy(ring[i*bs:], b) }
	s := block(4, 0)
	for i, n := range map[int]uint32{12: bs, 16: 8, 20: 1, 24: 2, 40: 19} {
		order.PutUint32(s[i:], n)
	}
	s[80] = 4
	copy(s[48:], uuid)
	order.PutUint32(s[252:], crc(s))
	put(0, s)
	desc := block(1, 0xffffffff)
	body := bytes.Repeat([]byte{0x45}, bs)
	order.PutUint32(desc[12:], 42)
	order.PutUint32(desc[16:], 10)
	order.PutUint32(desc[24:], crc(uuid, desc[8:12], body))
	order.PutUint32(desc[bs-4:], crc(uuid, desc))
	put(7, desc)
	put(1, body)
	commit := block(2, 0xffffffff)
	order.PutUint32(commit[16:], crc(uuid, commit))
	put(2, commit)
	revoke := block(5, 0)
	order.PutUint32(revoke[12:], 24)
	order.PutUint64(revoke[16:], 42)
	order.PutUint32(revoke[bs-4:], crc(uuid, revoke))
	put(3, revoke)
	commit = block(2, 0)
	order.PutUint32(commit[16:], crc(uuid, commit))
	put(4, commit)
	return ring
}
func TestJournal(t *testing.T) {
	for _, test := range []string{"complete", "header", "descriptor", "data", "commit", "revoke", "missing", "identity", "cancel"} {
		t.Run(test, func(t *testing.T) {
			b := fixture()
			id := bytes.Clone(uuid)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var gaps []f.Span
			switch test {
			case "header":
				b[280] ^= 1
			case "descriptor":
				b[bs*7+14] ^= 1
			case "data":
				b[bs+300] ^= 1
			case "commit":
				b[bs*2+15] ^= 1
			case "revoke":
				b[bs*3+23] ^= 1
			case "missing":
				gaps = []f.Span{{Offset: bs, Length: 16}}
			case "identity":
				id[1] ^= 1
			case "cancel":
				cancel()
			}
			v, _ := f.ReaderView("journal", "v1", bytes.NewReader(b), int64(len(b)), gaps)
			got, e := jbd2.Scan(ctx, v, id, bs, 100)
			switch test {
			case "header", "identity", "missing", "cancel":
				if e == nil {
					t.Fatal(got)
				}
			case "complete":
				if e != nil || got.Rejected != 0 || len(got.Transactions) != 2 || got.Transactions[1].Blocks[0].Target != 42 || got.Transactions[0].Revoked[0] != 42 {
					t.Fatal(e, got)
				}
			default:
				if e != nil || got.Rejected == 0 || len(got.Transactions) > 1 || len(got.Transactions) == 1 && len(got.Transactions[0].Blocks) > 0 {
					t.Fatal(e, got)
				}
			}
		})
	}
}
