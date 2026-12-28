package fast_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"testing"

	"github.com/zorrozou/dre/internal/fs/ext4/fast"
	"github.com/zorrozou/dre/internal/fs/ext4/jbd2"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

var le = binary.LittleEndian

// Deliberately compute over the whole prefix at once, independent of
// incremental tag and block boundaries in the reader.
func makeLog(bs, spare int, tid uint32, change string) []byte {
	data := make([]byte, bs*5)
	var covered []byte
	for slot := 1; slot <= 3; slot++ {
		b := data[slot*bs : (slot+1)*bs]
		off := 0
		write := func(k uint16, n int) []byte {
			le.PutUint16(b[off:], k)
			le.PutUint16(b[off+2:], uint16(n))
			off += n + 4
			return b[off-n : off]
		}
		if slot == 1 {
			head := write(9, 8)
			le.PutUint32(head[4:], tid)
			if change == "features" {
				head[0] = 1
			}
			switch change {
			case "long":
				write(6, 261)
			case "short":
				write(6, 131)
			case "no-name":
				write(3, 8)
			case "long-name":
				write(4, 264)
			case "unknown":
				write(10, 16)
			case "extra-head":
				write(9, 8)
			case "short-add":
				write(1, 15)
			case "short-delete":
				write(2, 11)
			default:
				write(6, 260)[8] = 27
			}
			write(7, bs-off-spare-4)
			covered = append(covered, b[:off]...)
			if spare == 1 {
				b[bs-1] = 122
			}
			continue
		}
		if slot == 2 {
			write(1, 16)
			write(3, 10)
			write(2, 12)
			write(4, 263)
		} else {
			write(5, 9)
			switch change {
			case "stale":
				tid--
			case "future":
				tid++
			case "mixed":
				spare = 1 - spare
			case "hole":
				clear(b)
				continue
			case "unterminated":
				write(7, bs-off-spare-4)
				continue
			}
		}
		if change == "two-spare" && slot == 2 {
			spare = 2
		}
		end := off + 8
		tail := write(8, bs-off-spare-4)
		le.PutUint32(tail, tid)
		covered = append(covered, b[:end]...)
		check := ^crc32.Update(0xffffffff, crc32.MakeTable(crc32.Castagnoli), covered)
		le.PutUint32(tail[4:], check)
		covered = nil
		if change == "broken-tail" && slot == 3 {
			tail[4] ^= 1
		}
	}
	if change == "payload" {
		data[bs+24] ^= 1
	}
	if change == "padding" {
		data[bs*2-3] ^= 1
	}
	if change == "missing-head" {
		data[bs] = 2
	}
	return data
}

func parse(ctx context.Context, b []byte, bs int, tid uint32, gaps ...f.Span) (fast.Stream, error) {
	v, e := f.ReaderView("fc", "v1", bytes.NewReader(b), int64(len(b)), gaps)
	if e != nil {
		return fast.Stream{}, e
	}
	return fast.Read(ctx, v, int64(bs), 256, jbd2.FastWindow{First: 1, End: uint32(len(b) / bs), Sequence: tid})
}
func check(t *testing.T, b []byte, s fast.Stream) {
	for _, g := range s.Groups {
		for _, r := range g.Records {
			if r.Offset < 0 || r.Offset+int64(len(r.Value)) > int64(len(b)) || !bytes.Equal(r.Value, b[r.Offset:r.Offset+int64(len(r.Value))]) {
				t.Fatal("lost provenance")
			}
		}
	}
}
func TestRead(t *testing.T) {
	for _, bs := range []int{1024, 2048, 4096, 65536} {
		for _, spare := range []int{0, 1} {
			for _, id := range []uint32{0, 7, 0xffffffff} {
				b := makeLog(bs, spare, id, "ok")
				s, e := parse(t.Context(), b, bs, id)
				if e != nil || s.Stale || s.Stop != "" || s.Sequence != id || len(s.Groups) != 2 || len(s.Groups[0].Records) != 5 || s.Groups[0].First != 1 || s.Groups[0].Last != 2 || s.Groups[1].Last != 3 || len(s.Groups[1].Records) != 1 {
					t.Fatal(bs, id, s, e)
				}
				check(t, b, s)
			}
		}
	}
	for _, bad := range []string{"features", "long", "short", "no-name", "long-name", "unknown", "extra-head", "short-add", "short-delete", "two-spare", "payload", "padding", "missing-head", "id", "first-gap", "last-gap", "cancel", "stale", "hole", "future", "mixed", "broken-tail", "unterminated"} {
		b := makeLog(1024, 0, 0, bad)
		ctx, cancel := context.WithCancel(t.Context())
		var gap []f.Span
		var id uint32
		switch bad {
		case "id":
			id = 1
		case "first-gap":
			gap = []f.Span{{Offset: 1025, Length: 1}}
		case "last-gap":
			gap = []f.Span{{Offset: 4094, Length: 1}}
		case "cancel":
			cancel()
		}
		s, e := parse(ctx, b, 1024, id, gap...)
		cancel()
		switch bad {
		case "hole", "stale", "future", "mixed", "broken-tail", "unterminated":
			if e != nil || len(s.Groups) != 1 || s.Stale != (bad == "stale") || (s.Stop == "") != (bad == "stale" || bad == "hole") {
				t.Fatal(bad, s, e)
			}
		default:
			if e == nil || len(s.Groups) != 0 {
				t.Fatal(bad, s, e)
			}
			if bad == "cancel" && !errors.Is(e, context.Canceled) {
				t.Fatal(bad, e)
			}
		}
	}
}

func FuzzFastStream(fz *testing.F) {
	for _, n := range []int{0, 1} {
		b := makeLog(1024, n, 23, "ok")
		fz.Add(uint16(0), byte(0), b[1024:1090])
	}
	fz.Fuzz(func(t *testing.T, at uint16, mask byte, data []byte) {
		if len(data) > 4096 {
			return
		}
		b := makeLog(1024, int(at&1), 23, "ok")
		i := int(at)%4096 + 1024
		copy(b[i:], data)
		b[i] ^= mask
		s, e := parse(t.Context(), b, 1024, 23)
		if e != nil && len(s.Groups) > 0 {
			t.Fatal("result after error")
		}
		check(t, b, s)
	})
}
