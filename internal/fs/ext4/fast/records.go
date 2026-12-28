// Package fast verifies the ext4 fast-commit stream. A record is exposed
// only after its complete group has been sealed by a matching TAIL.
package fast

import (
	"bytes"
	"context"
	"encoding/binary"
	"hash/crc32"

	"github.com/zorrozou/dre/internal/fs/ext4/jbd2"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type Kind uint16

const (
	Add Kind = 1 + iota
	Delete
	Create
	Link
	Unlink
	Inode
	pad
	tail
	head
)

// Offset is the byte position of Value, including the inode number
// when present. Keep it for tracing data back through the journal map.
type Record struct {
	Kind   Kind
	Offset int64
	Value  []byte
}

type Group struct {
	First, Last uint32
	CRC         uint32
	Records     []Record
}

type Stream struct {
	Sequence uint32
	Groups   []Group
	Stale    bool
	Stop     string
}

var (
	le    = binary.LittleEndian
	table = crc32.MakeTable(crc32.Castagnoli)
)

func length(k Kind, n int, slot int64) bool {
	switch k {
	case head:
		return n == 8
	case tail:
		return n >= 8
	case Inode:
		return n >= 132 && int64(n)-4 <= slot
	case Add:
		return n == 16
	case Delete:
		return n == 12
	case Link, Create, Unlink:
		return n >= 9 && n <= 263
	case pad:
		return true
	}
	return false
}

// Read returns only the leading, consecutive sealed groups. A malformed
// later group terminates the prefix; a read failure invalidates the scan.
func Read(ctx context.Context, v f.View, bs, slot int64, w jbd2.FastWindow) (Stream, error) {
	if ctx == nil || v == nil || bs < 1024 || bs > 65536 || bs&(bs-1) != 0 || slot < 128 || slot > bs || slot&(slot-1) != 0 || w.First == 0 || w.First >= w.End || w.End > 131072 || int64(w.End)*bs != v.Descriptor().Read.Length {
		return Stream{}, f.ErrRange
	}
	out := Stream{Sequence: w.Sequence}
	stop := func(s string) (Stream, error) {
		if len(out.Groups) == 0 {
			return Stream{}, f.ErrCorrupt
		}
		out.Stop = s
		return out, nil
	}
	if int64(w.End-w.First)*bs > 64<<20 {
		return Stream{}, f.ErrBudget
	}
	cur := Group{First: w.First}
	var crc uint32
	count := 0
	slack := -1
	for pos := w.First; pos < w.End; pos++ {
		if e := ctx.Err(); e != nil {
			return Stream{}, e
		}
		b, ok, e := f.Exact(ctx, v, int64(pos)*bs, bs)
		if e != nil {
			return Stream{}, e
		}
		if !ok {
			return Stream{}, f.ErrGap
		}
		if len(bytes.Trim(b, "\x00")) == 0 {
			if cur.First != pos {
				return stop("incomplete group before blank slot")
			}
			if len(out.Groups) == 0 {
				return Stream{}, f.ErrCorrupt
			}
			return out, nil
		}
		for i := 0; i < len(b); {
			if len(b)-i < 4 {
				return stop("truncated tag")
			}
			k, n := Kind(le.Uint16(b[i:])), int(le.Uint16(b[i+2:]))
			end := i + 4 + n
			if end > len(b) || !length(k, n, slot) {
				return stop("invalid tag or length")
			}
			val := b[i+4 : end : end]
			if (k == head) != (pos == w.First && i == 0) {
				return stop("missing or repeated head")
			}
			count++
			if count > 131072 {
				return Stream{}, f.ErrBudget
			}
			limit := end
			if k == tail {
				limit = i + 8
			}
			crc = ^crc32.Update(^crc, table, b[i:limit])
			if k == tail || k == pad {
				// Earlier writers exclude the final byte of every block from
				// the PAD and TAIL lengths. Do not include it in a CRC or value.
				left := len(b) - end
				if left > 1 || slack >= 0 && slack != left {
					return stop("inconsistent terminator length")
				}
				slack = left
				end = len(b)
			}
			switch k {
			case head:
				if le.Uint32(val) != 0 || le.Uint32(val[4:]) != w.Sequence {
					return Stream{}, f.ErrCorrupt
				}
			case tail:
				if le.Uint32(val[4:]) != crc {
					return stop("tail checksum mismatch")
				}
				if id := le.Uint32(val); id != w.Sequence {
					if len(out.Groups) > 0 && int32(id-w.Sequence) < 0 && int32(id-w.Sequence) > -131072 {
						out.Stale = true
						return out, nil
					}
					return stop("tail sequence mismatch")
				}
				cur.Last = pos
				cur.CRC = crc
				out.Groups = append(out.Groups, cur)
				cur = Group{First: pos + 1}
				crc = 0
			case pad:
			default:
				cur.Records = append(cur.Records, Record{Kind: k, Offset: int64(pos)*bs + int64(i) + 4, Value: bytes.Clone(val)})
			}
			if end == len(b) && k != tail && k != pad {
				return stop("missing block terminator")
			}
			i = end
		}
	}
	if cur.First != w.End {
		return stop("incomplete last group")
	}
	if len(out.Groups) == 0 {
		return Stream{}, f.ErrCorrupt
	}
	return out, nil
}
