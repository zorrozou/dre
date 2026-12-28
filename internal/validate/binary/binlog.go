package binary

import (
	"bytes"
	"context"
	"hash/crc32"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
)

const BinlogMagic = "\xfebin"
const (
	binlogHeader    = 19
	binlogMaxEvents = 1 << 18
	binlogQuery     = 2
	binlogStop      = 3
	binlogRotate    = 4
	binlogFormat    = 15
	binlogXID       = 16
)

// A v4 file starts with a format description event (FDE). We accept only
// the layout with a checksum descriptor and an independently valid FDE CRC.
// https://dev.mysql.com/doc/dev/mysql-server/8.4.13/page_protocol_replication_binlog_event.html
func BinlogHeader(b []byte) bool {
	return len(b) >= 9 && string(b[:4]) == BinlogMagic && b[8] == binlogFormat
}

type binlogFormatInfo struct {
	table       []byte
	active, crc bool
}

func binlogDescription(b []byte) (binlogFormatInfo, bool) {
	// Header, fixed v4 fields, post-header size table, algorithm and CRC32.
	var empty binlogFormatInfo
	if len(b) < 81+binlogFormat || len(b) > 81+255 || le.Uint16(b[19:]) != 4 || b[75] != binlogHeader {
		return empty, false
	}
	name, _, _ := bytes.Cut(b[21:71], []byte{0})
	if len(name) < 3 || name[0] < '0' || name[0] > '9' || !bytes.Contains(name, []byte(".")) {
		return empty, false
	}
	for _, ch := range name {
		if ch < 32 || ch > 126 {
			return empty, false
		}
	}
	table := b[76 : len(b)-5]
	alg := b[len(b)-5]
	if table[binlogQuery-1] != 13 || table[binlogStop-1] != 0 || table[binlogRotate-1] != 8 || alg > 1 {
		return empty, false
	}
	// A writer can change LOG_EVENT_BINLOG_IN_USE_F without changing the
	// checksum. Mask it only in the local checksum calculation, never in the
	// original bytes or the exported file.
	masked := bytes.Clone(b[:len(b)-4])
	masked[17] &^= 1
	if crc32.ChecksumIEEE(masked) != le.Uint32(b[len(b)-4:]) {
		return empty, false
	}
	return binlogFormatInfo{table: table, active: b[17]&1 != 0, crc: alg == 1}, true
}

// Check framing only. Payload bytes, SQL, identifiers and rotate destinations
// are never executed, used to select paths, or copied into evidence strings.
func (s scope) binlogBody(t byte, pos, n int64) (bool, error) {
	switch t {
	case binlogStop:
		return n == 0, nil
	case binlogRotate:
		if n <= 8 || n > 8+512 {
			return false, nil
		}
		b, ok, e := s.read(pos, n)
		if e != nil || !ok {
			return false, e
		}
		return le.Uint64(b) >= 4 && bytes.IndexByte(b[8:], 0) < 0, nil
	case binlogQuery:
		if n < 15 {
			return false, nil
		}
		h, ok, e := s.read(pos, 13)
		if e != nil || !ok {
			return false, e
		}
		end := int64(13) + int64(h[8]) + int64(le.Uint16(h[11:]))
		if end+1 >= n {
			return false, nil
		}
		cut, ok, e := s.read(pos+end, 1)
		return ok && cut[0] == 0, e
	case binlogXID:
		return n == 8, nil
	default:
		return n > 0, nil
	}
}

// Binlog recovers contiguous on-disk v4 event chains. A partial chain stops
// before the first unreadable, inconsistent or unsupported event. A final
// transaction is not an end-of-file marker.
func Binlog(ctx context.Context, v content.View, off int64, _ []int64, q c.Request) ([]validate.Match, error) {
	s, e := window(ctx, v, off, q, "binlog")
	if e != nil {
		return nil, e
	}
	header, ok, e := s.read(0, 9)
	if e != nil || !ok || !BinlogHeader(header) {
		return nil, e
	}
	head, ok, e := s.read(4, binlogHeader)
	if e != nil {
		return nil, e
	}
	if !ok {
		return s.short(9)
	}
	size := int64(le.Uint32(head[9:]))
	if size < 81+binlogFormat || size > 81+255 || int64(le.Uint32(head[13:])) != 4+size {
		return s.result(9, "failed", "invalid binary log format length or position")
	}
	desc, ok, e := s.read(4, size)
	if e != nil {
		return nil, e
	}
	if !ok {
		return s.short(9)
	}
	info, ok := binlogDescription(desc)
	if !ok {
		return s.result(9, "failed", "unsupported binary log descriptor or incorrect format CRC")
	}
	pos := 4 + size
	first := pos
	var trailer int64
	if info.crc {
		trailer = 4
	}
	stop := func(kind, why string) ([]validate.Match, error) {
		if pos == first {
			return s.result(first, kind, why)
		}
		return s.result(pos, "prefix", why+"; only preceding whole binary log events, no proof of committed transactions")
	}
	for i := 0; i < binlogMaxEvents; i++ {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		h, ok, e := s.read(pos, binlogHeader)
		if e != nil {
			return nil, e
		}
		if !ok {
			return stop("unbounded", "no closing binary log event")
		}
		t := h[4]
		size = int64(le.Uint32(h[9:]))
		if t <= 1 || t == binlogFormat || int(t) > len(info.table) {
			return stop("failed", "unsupported binary log event type")
		}
		body := size - binlogHeader - trailer
		if body < int64(info.table[t-1]) || int64(le.Uint32(h[13:]))-size != pos {
			return stop("failed", "inconsistent binary log event length or next position")
		}
		if size > s.limit-pos {
			return stop("unbounded", "truncated binary log event")
		}
		// Read the whole event in bounded chunks even for checksum-off logs.
		sum, ok, e := s.storedCRC(pos, size-trailer)
		if e != nil {
			return nil, e
		}
		if !ok {
			return stop("unbounded", "missing binary log event bytes")
		}
		if info.crc {
			crc, ok, e := s.read(pos+size-4, 4)
			if e != nil {
				return nil, e
			}
			if !ok {
				return stop("unbounded", "missing binary log event checksum")
			}
			if le.Uint32(crc) != sum {
				return stop("failed", "binary log event CRC mismatch")
			}
		}
		valid, e := s.binlogBody(t, pos+binlogHeader, body)
		if e != nil {
			return nil, e
		}
		if !valid {
			return stop("failed", "invalid binary log event body")
		}
		pos += size
		if t == binlogStop || t == binlogRotate {
			if info.active {
				return stop("unbounded", "binary log marked in use")
			}
			if info.crc {
				return s.result(pos, "passed", "binary log v4 positions, closing event and event CRCs agree; transactions not replayed")
			}
			return s.result(pos, "structured", "binary log v4 positions and closing event agree; no event payload checksums")
		}
	}
	return stop("unbounded", "binary log event count limit")
}
