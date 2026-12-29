package ext4

import (
	"context"
	"fmt"
	"math"
	"sort"

	"github.com/zorrozou/dre/internal/fs/ext4/jbd2"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

var _ f.ReplaySelector = Driver{}

func (cfg Driver) WithReplayPoint(sequence uint64) (f.Driver, error) {
	if !cfg.replay || cfg.replayed || cfg.fastCommit || cfg.backup || cfg.methods != journalMethod || cfg.replayAt != nil || sequence > math.MaxUint32 {
		return nil, fmt.Errorf("ext4 replay points require replay-journal or replay-empty and a 32-bit sequence: %w", f.ErrRange)
	}
	point := uint32(sequence)
	cfg.replayAt = &point
	return cfg, nil
}

// Inspect later targets without admitting those transactions to history.
// A block written (or revoked) after the cut may already have reached
// its home location. Mask it unless an applicable earlier write wins.
func (r *replayState) laterTargets(ctx context.Context, later []jbd2.Transaction, protected map[uint64]bool) (map[uint64]bool, error) {
	d := r.before
	mask := make(map[uint64]bool)
	for _, tx := range later {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		for _, b := range tx.Revoked {
			if protected[b] || b < uint64(d.first) || d.metadataBlock(int64(b)) {
				return nil, f.ErrCorrupt
			}
			mask[b] = true
		}
		for _, ref := range tx.Blocks {
			if protected[ref.Target] || ref.Target < uint64(d.first) {
				return nil, f.ErrCorrupt
			}
			mask[ref.Target] = true
		}
	}
	return mask, nil
}

func (r *replayState) pinnedView(ctx context.Context, v f.Volume, patches []f.Run, mask map[uint64]bool) (*f.ReplayView, error) {
	d := r.before
	if len(patches) > 65536-len(mask) {
		return nil, f.ErrBudget
	}
	for b := range mask {
		patches = append(patches, f.Run{Span: f.Span{Offset: int64(b) * d.block, Length: d.block}, State: f.Missing, Reason: "replay point has no applicable earlier copy for this modified or revoked block"})
	}
	if e := r.indexPayloads(ctx); e != nil {
		return nil, e
	}
	return v.ReplayWithGaps(ctx, fmt.Sprintf("pending-ext4-at-%08x", *r.point), d.member.ID, patches)
}

// Some files, including historical inline data, already point directly
// into the journal. Only the retained, verified payloads can be sources.
// Never authorize the whole journal inode, a later page or a descriptor
// body. An escaped magic prefix is exactly four bytes at the log header.
func (r *replayState) indexPayloads(ctx context.Context) error {
	bs := r.before.block
	for _, tx := range r.log.Index.Transactions {
		if e := ctx.Err(); e != nil {
			return e
		}
		prefix := false
		for _, ref := range tx.Blocks {
			off, e := logPhysical(r.h.mapping, int64(ref.LogBlock)*bs, bs)
			if e != nil {
				return e
			}
			span := f.Span{Offset: off, Length: bs}
			if ref.Escaped {
				if !prefix {
					mark, e := logPhysical(r.h.mapping, int64(tx.Start)*bs, 4)
					if e != nil {
						return e
					}
					r.journal = append(r.journal, f.Span{Offset: mark, Length: 4})
					prefix = true
				}
				span.Offset += 4
				span.Length -= 4
			}
			r.journal = append(r.journal, span)
		}
	}
	sort.Slice(r.journal, func(i, j int) bool { return r.journal[i].Offset < r.journal[j].Offset })
	for i := 1; i < len(r.journal); i++ {
		if r.journal[i-1].End() > r.journal[i].Offset {
			return f.ErrCorrupt
		}
	}
	return nil
}

// Even a byte with no later journal entry could have been changed by
// ordinary file writes. After translation permit only journal references
// and native holes from the verified object, never a current home copy.
func (r *replayState) pinObject(o *f.Object) {
	o.Key.Snapshot = fmt.Sprintf("replay-at-%08x-%s", *r.point, o.Key.Snapshot)
	o.Links = nil
	var lost int64
	for i, m := range o.Runs {
		if m.State != f.Data {
			continue
		}
		j := sort.Search(len(r.journal), func(i int) bool { return r.journal[i].End() > m.Physical })
		if m.Member == r.before.member.ID && j < len(r.journal) && r.journal[j].Contains(f.Span{Offset: m.Physical, Length: m.Length}) {
			continue
		}
		o.Runs[i] = f.Run{Span: m.Span, State: f.Missing, Reason: "no verified journal payload for requested replay point"}
		lost += m.Length
	}
	if lost > 0 {
		o.Evidence = append(o.Evidence, f.Finding{Check: "ext4 replay point data", Result: "incomplete", Reason: fmt.Sprintf("withheld %d bytes without committed journal copies", lost)})
	}
}
