package ext4

import (
	"context"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"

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

// An inline historical inode on a separate member already has final
// physical addresses. It cannot be translated through a data-member
// overlay. Only allow the complete, direct sequence of checked bytes.
func (r *replayState) translate(ctx context.Context, o *f.Object) ([]f.Run, error) {
	runs := o.Runs
	if r.h.external == "" || !slices.ContainsFunc(runs, func(a f.Run) bool { return a.Member == r.h.external }) {
		return r.overlay.Translate(ctx, runs)
	}
	if r.point == nil || len(runs) > 2 || o.Key.Snapshot == "" || o.Status == f.Live {
		return nil, f.ErrCorrupt
	}
	var at int64
	for _, a := range runs {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		if a.Offset != at || a.State != f.Data || !a.Span.Valid() || a.Unit != nil || !f.ValidText(a.Reason, 2048) || !r.verifiedPayload(a) {
			return nil, f.ErrCorrupt
		}
		at = a.End()
	}
	if at != o.Size {
		return nil, f.ErrCorrupt
	}
	if e := r.inlineSource(ctx, o); e != nil {
		return nil, e
	}
	return runs, nil
}

// A direct journal reference is permitted only for an inline value.
// Re-derive its two possible ranges from the checked, historical slot.
// No generic metadata page or adjacent inode becomes a file payload.
func (r *replayState) inlineSource(ctx context.Context, o *f.Object) error {
	d, h := r.before, r.h
	n, err := strconv.ParseInt(o.Key.Object, 10, 64)
	if err != nil || n < d.firstInode || n > d.inodes || d.systemInode(uint32(n)) || o.Key.Volume != d.id ||
		len(o.Runs) == 0 || len(o.Runs) > 2 || o.Runs[0].Physical < 40 {
		return f.ErrCorrupt
	}
	loc := d.groupsData[(n-1)/d.ipg].table*d.block + ((n-1)%d.ipg)*d.inodeSize
	block := uint64(loc / d.block)
	slot := loc % d.block
	first := o.Runs[0].Physical - 40
	if first%d.block != slot || d.inodeSize > d.block-slot {
		return f.ErrCorrupt
	}
	for _, ch := range h.byBlock[block] {
		if e := ctx.Err(); e != nil {
			return e
		}
		if h.blocked(block, ch.order) {
			break
		}
		if int64(ch.ref.LogBlock) != first/d.block {
			continue
		}
		if ch.ref.Target != block || ch.order < 0 || ch.order >= len(h.index.Transactions) ||
			o.Key.Snapshot != fmt.Sprintf("jbd2-%08x", h.index.Transactions[ch.order].Sequence) {
			return f.ErrCorrupt
		}
		page, base, e := h.read(ctx, ch.ref, d.block)
		if e != nil {
			return e
		}
		if base+slot != first {
			return f.ErrCorrupt
		}
		in, e := d.decodeInode(n, first, page[slot:slot+d.inodeSize])
		if e != nil || in.kind != modeFile || in.flags&inlineFlag == 0 || in.size != o.Size || in.links == 0 || in.dtime != 0 ||
			o.Key.Generation != strconv.FormatUint(uint64(in.gen), 10) {
			return f.ErrCorrupt
		}
		wanted, e := d.mapping(ctx, in)
		if e != nil {
			return e
		}
		for i := range wanted {
			wanted[i].Member = h.external
		}
		if !slices.Equal(wanted, o.Runs) {
			return f.ErrCorrupt
		}
		return nil
	}
	return f.ErrCorrupt
}

func (r *replayState) verifiedPayload(m f.Run) bool {
	if len(r.h.mapping) == 0 || m.Member != r.h.mapping[0].Member {
		return false
	}
	j := sort.Search(len(r.journal), func(i int) bool { return r.journal[i].End() > m.Physical })
	return j < len(r.journal) && r.journal[j].Contains(f.Span{Offset: m.Physical, Length: m.Length})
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
		if r.verifiedPayload(m) {
			continue
		}
		o.Runs[i] = f.Run{Span: m.Span, State: f.Missing, Reason: "no verified journal payload for requested replay point"}
		lost += m.Length
	}
	if lost > 0 {
		o.Evidence = append(o.Evidence, f.Finding{Check: "ext4 replay point data", Result: "incomplete", Reason: fmt.Sprintf("withheld %d bytes without committed journal copies", lost)})
	}
}
