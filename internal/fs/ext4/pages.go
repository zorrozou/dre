package ext4

import (
	"context"
	"fmt"

	"github.com/zorrozou/dre/internal/fs/ext4/jbd2"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	versions "github.com/zorrozou/dre/pkg/history"
)

// The ordinal is a rank in an accepted, contiguous run of transactions.
// The index and its block references never leave this job's scanner.
type pageIndex = versions.Index[uint64, jbd2.Reference]
type pageRecord = versions.Record[uint64, jbd2.Reference]

func (h *history) buildPages(ctx context.Context, id string) error {
	if h.pages != nil {
		return nil
	}
	tx := h.index.Transactions
	if len(tx) == 0 {
		return f.ErrGap
	}
	window := versions.Window{Timeline: fmt.Sprintf("jbd2/%s/%d/%d", id, tx[len(tx)-1].Sequence, tx[0].Sequence), Start: 1, End: uint64(len(tx))}
	var all []pageRecord
	for i, t := range tx {
		if e := ctx.Err(); e != nil {
			return e
		}
		if len(t.Blocks)+len(t.Revoked) > 1<<20-len(all) {
			return f.ErrBudget
		}
		order := h.stamp(i).Order
		for _, ref := range t.Blocks {
			all = append(all, pageRecord{Key: ref.Target, Order: order, State: versions.Present, Value: ref})
		}
		for _, b := range t.Revoked {
			all = append(all, pageRecord{Key: b, Order: order, State: versions.Revoked})
		}
	}
	ix, e := versions.New(ctx, window, all)
	if e != nil {
		return e
	}
	h.pages = ix
	h.timeline = window.Timeline
	return nil
}

type priorTree struct {
	verify         *extentTarget
	log            *history
	when           versions.Stamp
	indirect       bool
	reads, missing int
	trace          []f.Finding
}

// Resolve only metadata in the selected commit, never a present-day disk
// substitute for an unavailable old index. The actual data is still checked
// against current allocation, subsequent transactions and reuse evidence.
func (t *priorTree) lookup(ctx context.Context, b, blockSize int64) ([]byte, error) {
	r, e := t.log.pages.At(ctx, uint64(b), t.when)
	if e != nil {
		return nil, e
	}
	if r.State != versions.Present || t.indirect && r.Order != t.when.Order {
		t.missing++
		return nil, f.ErrGap
	}
	data, physical, e := t.log.read(ctx, r.Value, blockSize)
	if e != nil {
		return nil, e
	}
	t.reads++
	if len(t.trace) < 16 {
		seq := t.log.index.Transactions[len(t.log.index.Transactions)-int(r.Order)].Sequence
		t.trace = append(t.trace, f.Finding{Check: "journal index reference", Result: "read", Reason: fmt.Sprintf("filesystem block %d, transaction %d, journal block %d at member offset %d", b, seq, r.Value.LogBlock, physical)})
	}
	return data, nil
}

func (s *scanner) historicalRuns(ctx context.Context, h *history, old inode, order int, obj *f.Object) ([]f.Run, error) {
	d := s.d
	indirect := old.flags&(inlineFlag|extentFlag) == 0
	if !indirect && (old.flags&extentFlag == 0 || u16(old.bytes, 46) == 0) || indirect && old.size <= 12*d.block {
		return d.mapping(ctx, old)
	}
	if e := h.buildPages(ctx, d.id); e != nil {
		return nil, e
	}
	tree := &priorTree{log: h, when: versions.Stamp{Timeline: h.timeline, Order: h.stamp(order).Order}, indirect: indirect}
	runs, e := d.walkMapping(ctx, old, nil, tree)
	if e != nil {
		return nil, e
	}
	result := "resolved"
	if tree.missing != 0 {
		result = "incomplete"
	}
	kind := "extent"
	if indirect {
		kind = "indirect"
	}
	obj.Evidence = append(obj.Evidence, f.Finding{Check: "historical index", Result: result, Reason: fmt.Sprintf("%s pages as of transaction %d: %d read, %d unavailable, first %d references recorded", kind, h.index.Transactions[order].Sequence, tree.reads, tree.missing, len(tree.trace))})
	obj.Evidence = append(obj.Evidence, tree.trace...)
	return runs, nil
}
