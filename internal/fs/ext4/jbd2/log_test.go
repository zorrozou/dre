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

func resign(b []byte, off int) {
	order.PutUint32(b[off:], 0)
	order.PutUint32(b[off:], crc(uuid, b))
}
func pin(r []byte, head uint32) {
	order.PutUint32(r[88:], head)
	order.PutUint32(r[252:], 0)
	order.PutUint32(r[252:], crc(r[:bs]))
}
func scan(t *testing.T, r []byte) jbd2.Index {
	t.Helper()
	v, e := f.ReaderView("ring", "v1", bytes.NewReader(r), int64(len(r)), nil)
	if e != nil {
		t.Fatal(e)
	}
	idx, e := jbd2.Scan(t.Context(), v, uuid, bs, 100)
	if e != nil {
		t.Fatal(e)
	}
	return idx
}

func TestPhysicalContinuity(t *testing.T) {
	for _, tc := range []struct {
		name    string
		kept    int
		barrier bool
	}{
		{"head", 2, false}, {"standalone", 3, false}, {"two", 4, false}, {"missing-start", 0, true}, {"lost-latest", 0, true}, {"wrong-head", 0, true},
		{"detached", 1, true}, {"reused", 0, true}, {"age", 0, true}, {"orphan", 0, true}, {"moved", 2, false},
		{"foreign", 1, true}, {"explicit", 2, false}, {"escape", 2, false}, {"fake-escape", 1, true}, {"override", 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := fixture()
			head := uint32(5)
			desc := r[7*bs:]
			put := func(i int, b []byte) { copy(r[i*bs:], b) }
			addCommit := func(i int, id uint32) {
				c := block(2, id)
				resign(c, 16)
				put(i, c)
			}
			switch tc.name {
			case "standalone", "two":
				addCommit(5, 1)
				head = 6
				if tc.name == "two" {
					addCommit(6, 2)
					head = 7
				}
				order.PutUint32(r[24:], head-3)
			case "missing-start":
				clear(r[3*bs : 4*bs])
			case "lost-latest":
				clear(r[3*bs : 5*bs])
			case "wrong-head":
				head = 6
			case "detached":
				put(4, bytes.Clone(r[3*bs:5*bs]))
				clear(r[3*bs : 4*bs])
				head = 6
			case "reused":
				order.PutUint32(r[2*bs+8:], 0)
				resign(r[2*bs:3*bs], 16)

			case "age":
				head = 0
				order.PutUint32(r[24:], 5)
			case "orphan":
				clear(r[bs:])
				addCommit(4, 1)
			case "moved":
				// Shift all records together two slots in the seven-slot ring.
				before := bytes.Clone(r)
				for i := 1; i < 8; i++ {
					put(1+(i+1)%7, before[i*bs:(i+1)*bs])
				}
				head = 7
			case "foreign", "explicit":
				order.PutUint32(desc[16:], 8)
				copy(desc[28:], uuid)
				if tc.name == "foreign" {
					desc[32] ^= 1
				}
				resign(desc, bs-4)
			case "escape", "fake-escape":
				order.PutUint32(desc[16:], 11)
				if tc.name == "escape" {
					clear(r[bs : bs+4])
				}
				order.PutUint32(desc[24:], crc(uuid, desc[8:12], r[bs:2*bs]))
				resign(desc, bs-4)
			case "override":
				order.PutUint32(desc[16:], 2)
				copy(desc[28:44], desc[12:28])
				order.PutUint32(desc[32:], 10)
				resign(desc, bs-4)
				put(6, desc)
				put(7, r[bs:2*bs])
			}
			pin(r, head)
			idx := scan(t, r)
			if len(idx.Transactions) != tc.kept || (idx.Barrier != "") != tc.barrier || (idx.Rejected > 0) != tc.barrier {
				t.Fatal(idx)
			}
			if tc.name == "escape" && !idx.Transactions[1].Blocks[0].Escaped {
				t.Fatal(idx)
			}
			if tc.name == "standalone" && (idx.Transactions[0].LogBlocks != 1 || idx.Transactions[0].Commit != 5) {
				t.Fatal(idx)
			}
		})
	}
}

func TestExternalRing(t *testing.T) {
	user := []byte("distinct-fs-uuid")
	for _, mode := range []string{"valid", "missing", "wrong-user", "unused", "shared", "foreign-log", "self", "truncated", "wrong-limit", "wrong-start", "damaged", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			// Keep an unrelated header-shaped prefix at block 0. The external
			// header is at block 2 for 1 KiB blocks. Positions stay absolute.
			b := append(bytes.Clone(fixture()[:2*bs]), fixture()...)
			header := b[2*bs : 3*bs]
			owner, id := bytes.Clone(user), bytes.Clone(uuid)
			order.PutUint32(header[16:], 10)
			order.PutUint32(header[20:], 3)
			order.PutUint32(header[64:], 1)
			copy(header[256:], owner)
			var gaps []f.Span
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			switch mode {
			case "missing":
				gaps = []f.Span{{Offset: bs*2 + 123, Length: 1}}
			case "wrong-user":
				owner[0] ^= 1
			case "unused":
				order.PutUint32(header[64:], 0)
			case "shared":
				order.PutUint32(header[64:], 2)
			case "foreign-log":
				id[0] ^= 1
			case "self":
				owner = id
			case "truncated":
				b = b[:len(b)-1]
			case "wrong-limit":
				order.PutUint32(header[16:], 9)
			case "wrong-start":
				order.PutUint32(header[20:], 1)
			case "cancel":
				cancel()
			}
			pin(header, 7)
			if mode == "damaged" {
				header[290] ^= 1
			}
			v, e := f.ReaderView("journal", "1", bytes.NewReader(b), int64(len(b)), gaps)
			if e != nil {
				t.Fatal(e)
			}
			result, e := jbd2.ScanExternal(ctx, v, id, owner, bs, 100)
			if mode == "valid" {
				if e != nil || len(result.Transactions) != 2 || result.Head != 7 || result.Rejected != 0 {
					t.Fatal(result, e)
				}
				tx := result.Transactions[1]
				if tx.Start != 9 || tx.Commit != 4 || len(tx.Blocks) != 1 || tx.Blocks[0].LogBlock != 3 || tx.Blocks[0].Target != 42 {
					t.Fatal(tx)
				}
			} else if e == nil || len(result.Transactions) != 0 {
				t.Fatal(mode, result, e)
			}
		})
	}
}
