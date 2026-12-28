package engine

import (
	"context"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/export"
	"github.com/zorrozou/dre/internal/job"
	"os"
	"sync"
)

func batchReservation(st job.Stage, p export.Part) job.Pending {
	return job.Pending{Temp: st.Temp, Object: st.Object, Receipt: c.Receipt{CandidateID: p.ID, File: p.Name, Logical: p.Logical, LimitedFrom: p.LimitedFrom, AssumedZero: p.AssumedZero}}
}

// Serialize exclusive file creation and reservation checkpoints. After
// every reservation is durable, independent readers can fill their own
// files. No worker publishes, advances the cursor or writes a job record.
// Join all launched workers on every exit, including a failed reservation.
func fillBatch(ctx context.Context, dir *os.Root, parts []export.Part, record func(job.Pending) error, writing func() error) ([]job.Pending, error) {
	if len(parts) < 2 || len(parts) > c.MaxExportWorkers {
		return nil, c.ErrRange
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	type signal struct {
		item job.Pending
		err  error
	}
	reserved := make(chan signal)
	begin := make(chan struct{})
	var wg sync.WaitGroup
	var hook sync.Mutex
	ready := make([]job.Pending, len(parts))
	for i, p := range parts {
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			sent := false
			result, e := export.Stage(ctx, dir, p.View, p, func(st job.Stage) error {
				sent = true
				reserved <- signal{item: batchReservation(st, p)}
				<-begin
				return ctx.Err()
			}, func() error {
				hook.Lock()
				defer hook.Unlock()
				if err := ctx.Err(); err != nil {
					return err
				}
				return writing()
			})
			if !sent {
				if e == nil {
					e = c.ErrCorrupt
				}
				reserved <- signal{err: e}
			}
			if e != nil {
				cancel(e)
				return
			}
			ready[i] = *result
		}()
		event := <-reserved
		if event.err != nil {
			cancel(event.err)
			break
		}
		if e := record(event.item); e != nil {
			cancel(e)
			break
		}
	}
	close(begin)
	wg.Wait()
	if e := context.Cause(ctx); e != nil {
		return nil, e
	}
	return ready, nil
}

// Never admit a later output ahead of a part that would exceed the
// write budget. Raw block artifacts and trimmed copies follow the
// ordinary outputs and retain their own serial accounting.
func batchWidth(q c.Request, written int64, parts []export.Part) int {
	width := min(q.ExportWidth(), len(parts))
	if width < 2 || width > c.MaxExportWorkers || written < 0 {
		return 0
	}
	if q.Budget.WriteBytes == 0 {
		return width
	}
	if written > q.Budget.WriteBytes {
		return 0
	}
	left := q.Budget.WriteBytes - written
	for i, v := range parts[:width] {
		if v.Logical.Length < 0 || v.Logical.Length > left {
			return i
		}
		left -= v.Logical.Length
	}
	return width
}

func (x *run) prepareBatch(dir *os.Root, parts []export.Part) error {
	st := x.state
	if st.Batch != nil || st.Pending != nil || st.Staging != nil || st.Cleanup != "" {
		return c.ErrCorrupt
	}
	st.Batch = &job.Batch{}
	ready, e := fillBatch(x.ctx, dir, parts, func(v job.Pending) error {
		st.Batch.Items = append(st.Batch.Items, v)
		return x.save("batch-reserved")
	}, func() error { return x.event("batch-writing") })
	if e != nil {
		return e
	}
	if e = x.file.Check(); e != nil {
		return e
	}
	st.Batch = &job.Batch{Ready: true, Items: ready}
	if !st.ValidBatch() {
		return c.ErrCorrupt
	}
	return x.save("batch-ready")
}

// Previously staged names are never instructions to publish or remove
// arbitrary files. Match all of them to the next authorized output spans
// before touching any. Incomplete writes are discarded by file identity.
func (x *run) reopenBatch(dir *os.Root, ordinary []export.Part, offset int) error {
	st := x.state
	b := st.Batch
	if b == nil {
		return nil
	}
	if !st.ValidBatch() {
		return c.ErrCorrupt
	}
	if st.Pending != nil {
		offset++
	}
	if offset > len(ordinary) || len(b.Items) > len(ordinary)-offset {
		return c.ErrCorrupt
	}
	for i, item := range b.Items {
		p := ordinary[offset+i]
		r := item.Receipt
		if b.Ready {
			if !matches(p, r) || r.Verified {
				return c.ErrCorrupt
			}
		} else if r.CandidateID != p.ID || r.File != p.Name || r.Logical != p.Logical || r.AssumedZero != p.AssumedZero || r.LimitedFrom != p.LimitedFrom {
			return c.ErrCorrupt
		}
	}
	if b.Ready {
		return nil
	}
	for i, v := range b.Items {
		stage := job.Stage{Temp: v.Temp, Object: v.Object, Candidate: v.Receipt.CandidateID, File: v.Receipt.File}
		if e := export.Discard(dir, ordinary[offset+i], stage); e != nil {
			return e
		}
	}
	st.Batch = nil
	return x.save("batch-reset")
}

func (x *run) stageNext(dir *os.Root, p export.Part, remaining []export.Part) error {
	st := x.state
	if st.Pending != nil {
		return c.ErrCorrupt
	}
	if st.Staging != nil {
		if st.Batch != nil {
			return c.ErrCorrupt
		}
		if e := export.Discard(dir, p, *st.Staging); e != nil {
			return e
		}
		st.Staging = nil
	}
	if st.Batch == nil {
		if width := batchWidth(st.Plan.Request, st.Report.Summary.Written, remaining); width > 1 {
			if e := x.prepareBatch(dir, remaining[:width]); e != nil {
				return e
			}
		}
	}
	if b := st.Batch; b != nil {
		if !b.Ready || len(b.Items) == 0 {
			return c.ErrCorrupt
		}
		next := b.Items[0]
		if !matches(p, next.Receipt) || next.Receipt.Verified {
			return c.ErrCorrupt
		}
		b.Items = b.Items[1:]
		if len(b.Items) == 0 {
			st.Batch = nil
		}
		st.Pending = &next
	} else {
		pending, e := export.Stage(x.ctx, dir, p.View, p, func(stage job.Stage) error {
			st.Staging = &stage
			return x.save("reserved")
		}, func() error { return x.event("writing") })
		if e != nil {
			return e
		}
		if e := x.file.Check(); e != nil {
			return e
		}
		st.Staging = nil
		st.Pending = pending
	}
	return x.save("intent")
}
