// Package lucene checks the public CodecUtil envelope used by Lucene.
// A footer match is not proof of a particular index, document or directory.
package lucene

import (
	"context"
	"encoding/binary"
	"fmt"
	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
	"hash/crc32"
	"sort"
)

const HeaderMagic uint32 = 0x3fd76c17
const FooterMagic uint32 = ^HeaderMagic
const maxTrailers = 512

type Match = validate.Match

// Check validates all plausible endings within the record budget. The checksum
// includes the footer magic and algorithm, excludes the final eight bytes and
// uses the IEEE polynomial. A missing body is not a checksum mismatch.
func Check(ctx context.Context, v content.View, off int64, footers []int64, maxSize int64) ([]Match, error) {
	bounds := v.Descriptor().Read
	if off < bounds.Offset || off >= bounds.End() || maxSize < 25 {
		return nil, c.ErrRange
	}
	end := off + min(maxSize, bounds.End()-off)
	prefix, ok, err := content.Exact(ctx, v, off, 5)
	if err != nil || !ok {
		return nil, err
	}
	if binary.BigEndian.Uint32(prefix) != HeaderMagic || prefix[4] >= 128 {
		return nil, nil
	}
	n := int64(prefix[4])
	headerLen := 9 + n
	if headerLen > end-off {
		return nil, nil
	}
	h, ok, err := content.Exact(ctx, v, off+5, n+4)
	if err != nil || !ok {
		return nil, err
	}
	for _, b := range h[:n] {
		if b >= 128 {
			return nil, nil
		}
	}
	name := string(h[:n])
	header := describe(name, int32(binary.BigEndian.Uint32(h[n:])))
	first := sort.Search(len(footers), func(i int) bool { return footers[i] >= off+headerLen })
	var valid, uncertain []Match
	var failed *Match
	at := off
	crc := uint32(0)
	gap := false
	for j := first; j < len(footers); j++ {
		pos := footers[j]
		if pos > end-16 {
			break
		}
		if j-first >= maxTrailers {
			return nil, fmt.Errorf("%w: too many possible Lucene trailers", c.ErrBudget)
		}
		f, ok, err := content.Exact(ctx, v, pos, 16)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		if binary.BigEndian.Uint32(f) != FooterMagic {
			continue
		}
		bad := Match{End: pos + 16, Codec: name, Header: header, Result: "failed", Reason: "unsupported footer algorithm"}
		if binary.BigEndian.Uint32(f[4:]) != 0 {
			if failed == nil {
				failed = &bad
			}
			continue
		}
		sum := binary.BigEndian.Uint64(f[8:])
		if sum > 0xffffffff {
			bad.Reason = "CRC32 upper word is nonzero"
			if failed == nil {
				failed = &bad
			}
			continue
		}
		if !gap {
			if pos+8 <= at {
				return nil, c.ErrCorrupt
			}
			err = v.Read(ctx, c.Span{Offset: at, Length: pos + 8 - at}, func(p content.Piece) error {
				if len(p.Bytes) == 0 {
					gap = true
				} else if !gap {
					crc = crc32.Update(crc, crc32.IEEETable, p.Bytes)
				}
				return nil
			})
			if err != nil {
				return nil, err
			}
		}
		at = pos + 8
		switch {
		case gap:
			uncertain = append(uncertain, Match{End: pos + 16, Codec: name, Header: header, Result: "unknown", Reason: "unreadable bytes prevent checksum verification"})
		case uint64(crc) == sum:
			valid = append(valid, Match{End: pos + 16, Codec: name, Header: header, Result: "passed", Reason: "CRC32 matches the codec envelope"})
		default:
			bad.Reason = "CRC32 mismatch"
			if failed == nil {
				failed = &bad
			}
		}
	}
	if len(valid) > 0 {
		return valid, nil
	}
	if len(uncertain) > 0 {
		if failed != nil {
			return append([]Match{*failed}, uncertain...), nil
		}
		return uncertain, nil
	}
	if failed != nil {
		return []Match{*failed}, nil
	}
	reason := "no complete footer within grant"
	if end < bounds.End() {
		reason = "record search limit reached"
	}
	return []Match{{End: off + headerLen, Codec: name, Header: header, Result: "unbounded", Reason: reason}}, nil
}
