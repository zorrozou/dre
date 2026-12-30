package jbd2

import (
	"fmt"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Through selects an exact active commit from an already checked ring.
// The returned index is still newest first. Transactions older than the
// recovery start stay available only as history. The other slice contains
// later commits and may be used to mask unsafe home blocks, never as data.
// The receiver and both results share immutable transaction storage.
func (a Active) Through(sequence uint32) (Active, []Transaction, error) {
	all := a.Index.Transactions
	if a.Pending <= 0 || a.Pending > len(all) || a.Incomplete || a.Start == 0 {
		return Active{}, nil, fmt.Errorf("complete active transactions required for a replay point: %w", f.ErrCorrupt)
	}
	// Subtraction is modulo 2^32. The active ring fits within 131072 blocks.
	distance := sequence - a.FirstSequence
	if uint64(distance) >= uint64(a.Pending) {
		return Active{}, nil, fmt.Errorf("requested sequence %d outside active window from %d through %d: %w", sequence, a.FirstSequence, all[0].Sequence, f.ErrRange)
	}
	skip := a.Pending - 1 - int(distance)
	if all[skip].Sequence != sequence {
		return Active{}, nil, f.ErrCorrupt
	}
	if skip != 0 {
		a.Index.Head = all[skip-1].Start
	}
	a.Index.Transactions = all[skip:len(all):len(all)]
	a.Pending -= skip
	return a, all[:skip:skip], nil
}
