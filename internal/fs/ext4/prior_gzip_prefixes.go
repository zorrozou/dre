package ext4

import (
	"crypto/sha256"
	"encoding/binary"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// The same mapping can survive as a short leaf, a stale root and a
// complete tree. Every run in these prefixes is physical data. Runs are
// already coalesced and ordered from zero, so each next start also fixes
// the previous length. Retain the end of the last run separately: a
// validated prefix can end inside a longer coalesced data run.
type physicalPrefixes map[[32]byte]int64

func extendPriorKey(prev [32]byte, r f.Run) [32]byte {
	var buf [48]byte
	copy(buf[:], prev[:])
	binary.LittleEndian.PutUint64(buf[32:], uint64(r.Offset))
	binary.LittleEndian.PutUint64(buf[40:], uint64(r.Physical))
	return sha256.Sum256(buf[:])
}

func (s *rawSearch) rememberShort(runs []f.Run) error {
	var key [32]byte
	if len(runs) == 0 {
		return f.ErrCorrupt
	}
	for _, r := range runs {
		if r.State != f.Data {
			return f.ErrCorrupt
		}
		key = extendPriorKey(key, r)
	}
	if s.shortArchive == nil {
		s.shortArchive = make(physicalPrefixes)
	}
	if s.shortArchive[key] == 0 && len(s.shortArchive) >= maxObservedNodes {
		return f.ErrBudget
	}
	s.shortArchive[key] = max(s.shortArchive[key], runs[len(runs)-1].End())
	return nil
}

// Remove only realized prefixes of checked results. A disjoint copy or
// a changed run sharing the same header is still a separate observation.
// A checksum error, missing range or exhausted budget is never cleared.
func (p physicalPrefixes) cover(runs []f.Run) {
	var key [32]byte
	for _, r := range runs {
		if len(p) == 0 || r.State != f.Data {
			return
		}
		key = extendPriorKey(key, r)
		if end := p[key]; end != 0 && end <= r.End() {
			delete(p, key)
		}
	}
}
