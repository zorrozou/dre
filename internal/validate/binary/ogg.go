package binary

import (
	"context"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
)

// RFC 3533 sections 4–6. Non-reflected CRC-32 with zero initial value
// and no final xor. The checksum field itself is treated as four zeros.
var oggTable = func() [256]uint32 {
	var table [256]uint32
	for i := range table {
		v := uint32(i) << 24
		for range 8 {
			top := v >> 31
			v <<= 1
			if top != 0 {
				v ^= 0x04c11db7
			}
		}
		table[i] = v
	}
	return table
}()

func oggCRC(h, laces, data []byte) uint32 {
	var sum uint32
	for _, part := range [][]byte{h[:22], {0, 0, 0, 0}, h[26:], laces, data} {
		for _, b := range part {
			sum = (sum << 8) ^ oggTable[byte(sum>>24)^b]
		}
	}
	return sum
}

func OggHeader(h []byte) bool {
	return len(h) >= 27 && string(h[:5]) == "OggS\x00" && (h[5] == 2 || h[5] == 6) && le.Uint32(h[18:]) == 0 && h[26] != 0
}

func PrepareOgg(ctx context.Context, v content.View, starts, _ []int64, q c.Request) (validate.Prepared, error) {
	return prepareRecords(ctx, v, starts, q, oggGroup)
}

func Ogg(ctx context.Context, v content.View, off int64, _ []int64, q c.Request) ([]validate.Match, error) {
	return oggGroup(ctx, v, off, q, nil)
}

type oggTrack struct {
	next                      uint32
	pending, ended, hasPacket bool
}

const (
	oggStreamLimit = 256
	oggPageLimit   = 1 << 20
)

// A group starts at BOS and closes when all interleaved streams reach
// EOS. A following group could be a chained stream or a separate file.
// There is no evidence to merge those two ranges on a raw volume.
func oggGroup(ctx context.Context, v content.View, off int64, q c.Request, owned recordSet) ([]validate.Match, error) {
	s, e := window(ctx, v, off, q, "ogg")
	if e != nil {
		return nil, e
	}
	tracks := make(map[uint32]oggTrack)
	var otherStarts []int64
	open := 0
	var pos int64
	dataPages := false
	stop := func(outcome, reason string) ([]validate.Match, error) {
		if pos == 0 {
			if s.limit < 27 {
				return nil, nil
			}
			return s.result(27, outcome, reason)
		}
		return s.result(pos, "prefix", reason+"; only preceding CRC-checked pages, no complete group")
	}
	for pages := 0; pages < oggPageLimit; pages++ {
		h, ok, e := s.read(pos, 27)
		if e != nil {
			return nil, e
		}
		if pos == 0 && (!ok || !OggHeader(h)) {
			return nil, nil
		}
		if !ok {
			return stop("unbounded", "missing Ogg page header or record limit")
		}
		if string(h[:5]) != "OggS\x00" || h[5]&^byte(7) != 0 {
			return stop("failed", "invalid Ogg page header")
		}
		bos, continued, eos := h[5]&2 != 0, h[5]&1 != 0, h[5]&4 != 0
		id, seq := le.Uint32(h[14:]), le.Uint32(h[18:])
		t, seen := tracks[id]
		if bos {
			if dataPages || seen || !OggHeader(h) {
				return stop("failed", "unexpected or repeated Ogg beginning of stream")
			}
			if len(tracks) >= oggStreamLimit {
				return stop("unbounded", "Ogg stream count limit")
			}
		} else if !seen || t.ended {
			return stop("failed", "Ogg page has no matching open stream")
		}
		if seq != t.next || continued != t.pending {
			return stop("failed", "inconsistent Ogg page sequence or continuation")
		}
		var laces, data []byte
		if n := int64(h[26]); n != 0 {
			laces, ok, e = s.read(pos+27, n)
			if e != nil {
				return nil, e
			}
			if !ok {
				return stop("unbounded", "unavailable Ogg segment table")
			}
		} else if continued {
			return stop("failed", "empty Ogg page cannot carry a continued packet")
		}
		size := int64(0)
		complete := false
		for _, n := range laces {
			size += int64(n)
			complete = complete || n < 255
		}
		header := int64(27 + len(laces))
		if size > 0 {
			data, ok, e = s.read(pos+header, size)
			if e != nil {
				return nil, e
			}
			if !ok {
				return stop("unbounded", "unavailable Ogg page data")
			}
		}
		if oggCRC(h, laces, data) != le.Uint32(h[22:]) {
			return stop("failed", "Ogg page CRC mismatch")
		}
		if len(laces) > 0 {
			if !complete && le.Uint64(h[6:]) != ^uint64(0) {
				return stop("failed", "Ogg page with no completed packet must have unknown granule position")
			}
			t.pending = laces[len(laces)-1] == 255
		}
		t.hasPacket = t.hasPacket || complete
		if eos && (t.pending || !t.hasPacket) {
			return stop("failed", "unfinished Ogg packet at end of stream")
		}
		if bos {
			if pos != 0 {
				otherStarts = append(otherStarts, off+pos)
			}
			open++
		} else {
			dataPages = true
		}
		t.next++
		if eos {
			t.ended = true
			open--
		}
		tracks[id] = t
		pos += header + size
		if open == 0 {
			// Suppress only actual component BOS headers of a fully verified group.
			// An unrelated Ogg file embedded in a packet is still independently checked.
			for _, start := range otherStarts {
				owned.claim(start)
			}
			return s.result(pos, "passed", "Ogg page CRCs, stream serials, sequence, packet continuity and all end flags verified; media contents not decoded")
		}
	}
	return stop("unbounded", "Ogg page count limit")
}
