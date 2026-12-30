package contracts

const (
	ReplayCatalogVersion = "+replay-catalog/1"
	MaxReplayDetails     = 64
)

// ReplayWindow is an observation of a verified continuous sequence in a
// circular log. It grants no access to older file contents. First and Last
// are inclusive, modulo 2^Bits. Recent is newest first. Journal addresses
// are log blocks relative to the journal, never physical member addresses.
type ReplayWindow struct {
	Bits      uint8          `json:"bits"`
	First     uint64         `json:"first,string"`
	Last      uint64         `json:"last,string"`
	Count     uint32         `json:"count"`
	RingStart uint32         `json:"ring_start"`
	RingEnd   uint32         `json:"ring_end"`
	Head      uint32         `json:"head"`
	Recent    []ReplayCommit `json:"recent"`
}

type ReplayCommit struct {
	Sequence    uint64 `json:"sequence,string"`
	Start       uint32 `json:"start"`
	Commit      uint32 `json:"commit"`
	Blocks      uint32 `json:"blocks"`
	Writes      uint32 `json:"writes"`
	Revocations uint32 `json:"revocations"`
}

// Valid checks the bounded summary, not payloads or the log's proof of
// commit. Each reported transaction must end immediately before its
// successor, including across ring and sequence wrap.
func (w *ReplayWindow) Valid() bool {
	if w == nil || w.Bits == 0 || w.Bits > 64 || w.Count == 0 ||
		w.RingEnd <= w.RingStart || w.Head < w.RingStart || w.Head >= w.RingEnd ||
		w.Count > w.RingEnd-w.RingStart || len(w.Recent) != int(min(w.Count, uint32(MaxReplayDetails))) {
		return false
	}
	mask := (uint64(1) << w.Bits) - 1
	if w.First > mask || uint64(w.Count-1) > mask || w.Last != (w.First+uint64(w.Count-1))&mask {
		return false
	}
	next := w.Head
	left := uint64(w.RingEnd - w.RingStart)
	for i, row := range w.Recent {
		if row.Sequence != (w.Last-uint64(i))&mask || row.Start < w.RingStart || row.Start >= w.RingEnd ||
			row.Commit < w.RingStart || row.Commit >= w.RingEnd || row.Blocks == 0 || uint64(row.Blocks) > left ||
			row.Writes >= row.Blocks || row.Blocks == 1 && row.Revocations != 0 {
			return false
		}
		after := row.Commit + 1
		if after == w.RingEnd {
			after = w.RingStart
		}
		if after != next {
			return false
		}
		// Use uint64 so a run near the end of a large ring cannot wrap.
		last := (uint64(row.Start-w.RingStart) + uint64(row.Blocks) - 1) % uint64(w.RingEnd-w.RingStart)
		if last != uint64(row.Commit-w.RingStart) {
			return false
		}
		next = row.Start
		left -= uint64(row.Blocks)
	}
	return left >= uint64(w.Count)-uint64(len(w.Recent))
}
