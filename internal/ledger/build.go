package ledger

import (
	"context"
	"encoding/json"
	"errors"
	"os"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/safefs"
)

type Result struct {
	ID            string
	Info          Info
	Size, Written int64
	Reused        bool
}

type Collect func(*Stream) (json.RawMessage, error)

// Build uses up to maxWrite logical bytes for both sort runs and the index.
// Output appears only after a full read back, by exclusive hard link. A
// replay can reuse a fully checked existing file, never replace it.
func Build(ctx context.Context, work string, maxWrite int64, collect Collect) (Result, error) {
	return build(ctx, work, maxWrite, collect, runCapacity)
}

func build(ctx context.Context, work string, maxWrite int64, collect Collect, capacity int) (Result, error) {
	var zero Result
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	if work == "" || maxWrite <= 0 || collect == nil || capacity <= 0 || capacity > runCapacity {
		return zero, c.ErrRange
	}
	root, err := openWork(work)
	if err != nil {
		return zero, err
	}
	defer root.Close()
	s := &Stream{ctx: ctx, root: root, limit: maxWrite, buf: make([]record, 0, capacity)}
	defer s.cleanup()
	metadata, err := collect(s)
	if err != nil {
		return zero, err
	}
	if len(metadata) > maxSourcesBytes {
		return zero, c.ErrBudget
	}
	if len(metadata) == 0 || !json.Valid(metadata) {
		return zero, c.ErrCorrupt
	}
	if err := s.spill(); err != nil {
		return zero, err
	}
	s.buf = nil
	f, tmp, err := safefs.Temp(root)
	if err != nil {
		return zero, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return zero, err
	}
	defer func() {
		if tmp != "" {
			discard(root, tmp, st)
		}
	}()
	p := pack{s: s, out: f}
	id, err := p.finish(metadata)
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return zero, err
	}
	verify := func(r *Reader) error {
		if r.Size() != p.size || r.Info() != p.dir.Info {
			return c.ErrCorrupt
		}
		return r.Check(ctx, nil)
	}
	if err := inspect(ctx, root, tmp, id, verify); err != nil {
		return zero, err
	}
	dst := name(id)
	cur, err := root.Lstat(tmp)
	if err != nil {
		return zero, err
	}
	if !os.SameFile(cur, st) {
		return zero, c.ErrIdentity
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	// Do not abandon a committed link on cancellation. Finish removing the
	// private staging name and syncing the directory first.
	reused := false
	if err := root.Link(tmp, dst); err != nil {
		if !errors.Is(err, os.ErrExist) {
			return zero, err
		}
		reused = true
	}
	if err := discard(root, tmp, st); err != nil {
		return zero, err
	}
	tmp = ""
	if err := safefs.SyncDir(root); err != nil {
		return zero, err
	}
	if err := inspect(ctx, root, dst, id, verify); err != nil {
		return zero, err
	}
	return Result{ID: id, Info: p.dir.Info, Size: p.size, Written: s.written, Reused: reused}, nil
}
