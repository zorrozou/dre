package jbd2

import (
	"context"
	"fmt"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// ScanRetained is limited to a clean internal journal on the primary
// filesystem. It does not supply an active replay, backup geometry,
// detached history or external-log binding. Scan stays strict.
func ScanRetained(ctx context.Context, v f.View, uuid []byte, blockSize int64, deviceBlocks uint64) (Index, error) {
	return scan(ctx, v, uuid, nil, blockSize, deviceBlocks, nil, true)
}

type gapPage struct {
	missing, zero, commit bool
	sequence              uint32
}
type gapSurvey struct {
	pages []gapPage
	count int
	first uint32
}

func (s *gapSurvey) missing(i uint32) {
	if !s.pages[i].missing {
		if s.count == 0 || i < s.first {
			s.first = i
		}
		s.count++
		s.pages[i] = gapPage{missing: true}
	}
}

// The gap may conceal leading records of the oldest assembled
// transaction, including a revoke before an otherwise valid descriptor.
// Require an independently valid preceding commit or a fully readable
// zero window beyond the longest possible descriptor plus its payloads.
func (s *gapSurvey) boundary(l *log, t Transaction) bool {
	at := t.Start
	before := func() uint32 {
		if at == l.first {
			at = l.last
		}
		at--
		return at
	}
	prev := s.pages[before()]
	if !prev.missing && prev.commit && prev.sequence+1 == t.Sequence {
		return true
	}
	if !prev.zero || prev.missing {
		return false
	}
	tags := (l.block - 16) / 16
	if tags+1 >= int64(l.last-l.first) {
		return false
	}
	for i := int64(0); i < tags; i++ {
		p := s.pages[before()]
		if p.missing || !p.zero {
			return false
		}
	}
	return true
}

func (s *gapSurvey) retain(l *log, idx Index) (Index, error) {
	if e := l.ctx.Err(); e != nil {
		return Index{}, e
	}
	rows := idx.Transactions
	if idx.Head == 0 || len(rows) == 0 || l.sequence-rows[0].Sequence > 2 {
		return Index{}, f.ErrGap
	}
	// Walk strictly backwards from the recorded head. Never bridge
	// a gap, even when a sequence number or a checksum looks plausible.
walk:
	for i, tx := range rows {
		if e := l.ctx.Err(); e != nil {
			return Index{}, e
		}
		at := tx.Start
		for n := uint32(0); n < tx.LogBlocks; n++ {
			if s.pages[at].missing {
				rows = rows[:i]
				break walk
			}
			at = l.next(at)
		}
	}
	for len(rows) > 0 {
		t := rows[len(rows)-1]
		if t.LogBlocks > 1 && s.boundary(l, t) {
			break
		}
		rows = rows[:len(rows)-1]
	}
	if len(rows) == 0 {
		return Index{}, f.ErrGap
	}
	idx.Transactions = rows
	idx.Unreadable = s.count
	if idx.Rejected == 0 {
		idx.Rejected = 1
	}
	why := fmt.Sprintf("incomplete journal coverage (missing blocks %d, first at journal block %d), verified %d consecutive commits before head block %d, oldest sequence %d", s.count, s.first, len(rows), idx.Head, rows[len(rows)-1].Sequence)
	if idx.Barrier != "" {
		why += ", " + idx.Barrier
	}
	idx.Barrier = why
	return idx, nil
}

// Reuse one upper-bound buffer across scans. Checking the potential
// predecessor pages during the first pass avoids retrying missing I/O.
var emptyJournalBlock [65536]byte
