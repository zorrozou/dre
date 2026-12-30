package ext4

import (
	"context"
	"errors"

	"github.com/zorrozou/dre/internal/fs/ext4/jbd2"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type replayCatalog struct{ Driver }

var _ f.ReplayCatalogDriver = replayCatalog{}

func (replayCatalog) ReplayCatalogOnly() bool { return true }

func (cfg replayCatalog) Open(ctx context.Context, v f.Volume, p f.Probe) (f.Scanner, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if !cfg.replay || cfg.fastCommit || cfg.replayAt != nil || cfg.target != nil {
		return nil, f.ErrRange
	}
	src, e := dataMember(v)
	if e != nil {
		return nil, e
	}
	stop := func(why string, e error) (f.Scanner, error) {
		if e != nil && !isolated(e) && !errors.Is(e, jbd2.ErrUnsupported) && !errors.Is(e, jbd2.ErrOwner) {
			return nil, e
		}
		if e != nil {
			why += ": " + e.Error()
		}
		return &f.ObjectList{Issues: []f.Finding{{Check: "ext4 replay points", Result: "unavailable", Reason: why}}}, nil
	}
	before, e := cfg.readDisk(ctx, src, p, 0)
	if e != nil {
		return stop("original geometry", e)
	}
	r := &replayState{before: before, survey: true}
	// Reuse the committed-ring and protected-target checks. No directory
	// walk, file extraction or interpretation of a selected branch occurs.
	if e = r.build(ctx, v); e != nil {
		return stop("invalid or unsupported active chain", e)
	}
	if r.log.Incomplete || r.log.Pending == 0 {
		return stop("a complete active log is required for point selection", nil)
	}
	window := replaySummary(r.log, uint32(r.h.mapping[len(r.h.mapping)-1].End()/before.block))
	if !window.Valid() {
		return stop("inconsistent active window", nil)
	}
	return f.ScanFunc(func(ctx context.Context, cursor uint64, limit int) (f.Batch, error) {
		if e := ctx.Err(); e != nil {
			return f.Batch{}, e
		}
		if cursor != 0 || limit < 1 {
			return f.Batch{}, f.ErrRange
		}
		return f.Batch{Done: true, Replay: &window}, nil
	}), nil
}

func replaySummary(a jbd2.Active, end uint32) f.ReplayWindow {
	if a.Incomplete || a.Pending < 1 || a.Pending > len(a.Index.Transactions) {
		return f.ReplayWindow{}
	}
	records := a.Index.Transactions[:a.Pending]
	w := f.ReplayWindow{Bits: 32, First: uint64(a.FirstSequence), Last: uint64(records[0].Sequence), Count: uint32(a.Pending), RingStart: a.FirstBlock, RingEnd: end, Head: a.Index.Head}
	for _, tx := range records[:min(a.Pending, f.MaxReplayDetails)] {
		w.Recent = append(w.Recent, f.ReplayCommit{Sequence: uint64(tx.Sequence), Start: tx.Start, Commit: tx.Commit, Blocks: tx.LogBlocks, Writes: uint32(len(tx.Blocks)), Revocations: uint32(len(tx.Revoked))})
	}
	return w
}
