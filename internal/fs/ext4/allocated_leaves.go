package ext4

import (
	"bytes"
	"context"
	"errors"
	"fmt"

	"github.com/zorrozou/dre/internal/fs/ext4/jbd2"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	versions "github.com/zorrozou/dre/pkg/history"
)

// An allocated block can contribute topology only. Never let a block
// with unknown allocation, a system area or a directory become a payload.
// Use the commit index to avoid probing unrelated allocated contents.
func (s *scanner) allocatedIndex(ctx context.Context) (*history, error) {
	if !s.scanAllocated {
		return nil, nil
	}
	for _, issue := range s.issues {
		if issue.Check == "ext4 system allocation" {
			return nil, nil
		}
	}
	h, e := s.journal(ctx)
	if e != nil {
		if !isolated(e) && !errors.Is(e, jbd2.ErrUnsupported) {
			return nil, e
		}
		h = &history{problem: "journal unavailable for allocated metadata"}
		s.history = h
	}
	if h == nil || h.problem != "" || h.usage == nil {
		return nil, nil
	}
	if e = h.buildPages(ctx, s.d.id); e != nil {
		if isolated(e) {
			return nil, nil
		}
		return nil, e
	}
	return h, nil
}

// Entries for a target are ordered from newest to oldest. A revoke
// in the same transaction cannot establish a usable historical version.
// A later deletion may retire the index: never replay it as live metadata.
func (s *scanner) mayObserve(h *history, page int64) bool {
	if h == nil || h.usage == nil || h.problem != "" || !s.scanAllocated || page <= 0 || page >= s.d.blocks || s.d.metadataBlock(page) {
		return false
	}
	if _, dir := s.directories[uint64(page)]; dir {
		return false
	}
	rows := h.byBlock[uint64(page)]
	if len(rows) == 0 {
		return false
	}
	revoke, found := h.revoked[uint64(page)]
	return !found || revoke != rows[0].order
}

func (s *scanner) checkAllocated(ctx context.Context, h *history, page int64, b []byte) (*change, error) {
	if !s.mayObserve(h, page) || h.usage == nil || h.problem != "" || int64(len(b)) != s.d.block {
		return nil, f.ErrCorrupt
	}
	row := h.byBlock[uint64(page)][0]
	if row.ref.Target != uint64(page) || row.order < 0 || row.order >= len(h.index.Transactions) {
		return nil, f.ErrCorrupt
	}
	when := versions.Stamp{Timeline: h.timeline, Order: h.stamp(row.order).Order}
	if h.pages == nil {
		return nil, f.ErrCorrupt
	}
	ref, e := h.pages.At(ctx, uint64(page), when)
	if e != nil {
		return nil, e
	}
	if ref.State != versions.Present || ref.Order != when.Order || ref.Value != row.ref {
		return nil, f.ErrCorrupt
	}
	saved, _, e := h.read(ctx, ref.Value, s.d.block)
	if e != nil {
		return nil, e
	}
	if !bytes.Equal(b, saved) {
		return nil, f.ErrCorrupt
	}
	return &row, nil
}

func (s *scanner) restrictAllocated(ctx context.Context, row *change, o *f.Object) error {
	h := s.history
	if row == nil || h == nil || h.usage == nil {
		return f.ErrCorrupt
	}
	runs, n, e := h.usage.RestrictDeleted(ctx, s.d.member, h.stamp(row.order), "", o.Runs)
	if e != nil {
		return e
	}
	o.Runs = runs
	if h.blocked(row.ref.Target, row.order) {
		o.Evidence = append(o.Evidence, f.Finding{Check: "retired extent page", Result: "historical", Reason: "a later transaction revoked this index; only the prior committed version was used, not a present-day owner or length"})
	}
	o.Evidence = append(o.Evidence, f.Finding{Check: "allocated extent page", Result: "corroborated", Reason: fmt.Sprintf("allocated member block %d identical to saved page in transaction %d, %d bytes isolated by subsequent usage; only free extents eligible, page excluded", row.ref.Target, h.index.Transactions[row.order].Sequence, n)})
	return nil
}
