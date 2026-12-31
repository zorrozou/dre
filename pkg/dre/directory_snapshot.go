package dre

import (
	"context"
	"github.com/zorrozou/dre/internal/engine"
	"github.com/zorrozou/dre/internal/job"
)

// readDirectorySnapshot requires a finished directory diagnostic and
// validates one atomic checkpoint. No path from the report is opened.
func (e *Engine) readDirectorySnapshot(ctx context.Context, work, id, pin string) (Report, string, error) {
	if err := ctx.Err(); err != nil {
		return Report{}, "", err
	}
	if e == nil || !job.ValidID(id) || pin != "" && !job.ValidID(pin) {
		return Report{}, "", ErrRange
	}
	var seal string
	st, err := engine.ReadSnapshot(work, id, &seal)
	if err != nil {
		return Report{}, "", err
	}
	if pin != "" && pin != seal {
		return Report{}, "", ErrIdentity
	}
	if err = engine.CheckDirectorySnapshot(ctx, e.registry, st, id); err != nil {
		return Report{}, "", err
	}
	return st.Report, seal, nil
}

// QueryDirectorySnapshot validates a saved diagnostic from a built-in
// driver. Pass an empty pin initially and the returned Snapshot on all
// subsequent pages. A gap filter requires a non-empty pin on every page.
func QueryDirectorySnapshot(ctx context.Context, work, id, pin string, q DirectoryTreeQuery) (DirectoryTreePage, error) {
	return defaultEngine().QueryDirectorySnapshot(ctx, work, id, pin, q)
}

// QueryDirectorySnapshot also accepts inspectors registered with this engine.
func (e *Engine) QueryDirectorySnapshot(ctx context.Context, work, id, pin string, q DirectoryTreeQuery) (DirectoryTreePage, error) {
	if err := ctx.Err(); err != nil {
		return DirectoryTreePage{}, err
	}
	if pin == "" && q.Filter.hasGap() {
		return DirectoryTreePage{}, ErrRange
	}
	r, seal, err := e.readDirectorySnapshot(ctx, work, id, pin)
	if err != nil {
		return DirectoryTreePage{}, err
	}
	page, err := BrowseDirectories(ctx, r, q)
	if err != nil {
		return DirectoryTreePage{}, err
	}
	if err = ctx.Err(); err != nil {
		return DirectoryTreePage{}, err
	}
	page.Snapshot = seal
	return page, nil
}
