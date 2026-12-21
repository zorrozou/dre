// Package fsdrivertest checks a filesystem driver's contract on small,
// explicitly supplied immutable fixtures. It opens no paths and writes
// no restored files. Use only trusted drivers, just as in the engine.
package fsdrivertest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/zorrozou/dre/internal/catalog"
	"github.com/zorrozou/dre/internal/driver"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type Outcome string

const (
	Matched     Outcome = "matched"
	NotMatched  Outcome = "not_matched"
	Unsupported Outcome = "unsupported"
)

type Options struct {
	// Expect defaults to Matched. For the other outcomes Open is never called.
	Expect Outcome
	// BatchSize defaults to 64. A second pass uses one object at a time
	// (or up to 128 when BatchSize is 1).
	BatchSize int
	// MaxBatches applies per pass. Every cursor in the first pass is also
	// replayed from a new Open. Keep expensive fixtures small.
	MaxBatches   int
	MaxObjects   int
	MaxReadBytes int64
	MaxBodyBytes int64
	MaxExpanded  int64
	// Optional independent SHA-256 values for complete objects. Use raw
	// driver keys without the engine-assigned StorageVersion.
	Digests map[f.Key]string
}

type Report struct {
	Driver                                      f.Spec
	Probe                                       f.Probe
	Batches, Reopens, Objects, Issues, Verified int
	ReadBytes, VerifiedBytes                    int64
}

func (o *Options) defaults() error {
	if o.Expect == "" {
		o.Expect = Matched
	}
	if o.Expect != Matched && o.Expect != Unsupported && o.Expect != NotMatched {
		return f.ErrRange
	}
	if o.BatchSize == 0 {
		o.BatchSize = 64
	}
	if o.MaxBatches == 0 {
		o.MaxBatches = 4096
	}
	if o.MaxObjects == 0 {
		o.MaxObjects = 4096
	}
	if o.MaxReadBytes == 0 {
		o.MaxReadBytes = 512 << 20
	}
	if o.MaxBodyBytes == 0 {
		o.MaxBodyBytes = 128 << 20
	}
	if o.MaxExpanded == 0 {
		o.MaxExpanded = f.DefaultExpansion
	}
	if o.BatchSize < 1 || o.BatchSize > 128 || o.MaxBatches < 1 || o.MaxBatches > 1<<20 || o.MaxObjects < 1 || o.MaxObjects > 100000 ||
		o.MaxReadBytes < 1 || o.MaxBodyBytes < 1 || o.MaxExpanded < 1 || len(o.Digests) > o.MaxObjects || o.Expect != Matched && len(o.Digests) != 0 {
		return f.ErrRange
	}
	for key, value := range o.Digests {
		if key.Object == "" || key.Volume == "" || key.StorageVersion != "" || len(value) != 64 {
			return f.ErrRange
		}
		if _, err := hex.DecodeString(value); err != nil {
			return f.ErrRange
		}
	}
	return nil
}

type check struct {
	ctx     context.Context
	driver  f.Driver
	vol     f.Volume
	options Options
	report  *Report
	seen    map[f.Key]bool
	order   [][32]byte
}

// Check compares two probes, a complete scan, a fresh open at every
// committed cursor and a different batch size. It also tests pre-canceled
// operations, validates mappings and checks any supplied original digests.
// A partial report accompanying an error does not establish conformance.
func Check(ctx context.Context, d f.Driver, v f.Volume, opts Options) (report Report, err error) {
	if ctx == nil || d == nil {
		return report, f.ErrRange
	}
	if e := ctx.Err(); e != nil {
		return report, e
	}
	if err = opts.defaults(); err != nil {
		return report, err
	}
	registry, e := driver.New(d)
	if e != nil {
		return report, e
	}
	report.Driver = d.Spec()
	if _, _, e = registry.Resolve([]string{report.Driver.Name}); e != nil {
		return report, e
	}
	meter := &budget{left: opts.MaxReadBytes}
	vol, e := meter.watch(d, v)
	if e != nil {
		return report, fmt.Errorf("members: %w", e)
	}
	defer func() {
		meter.mu.Lock()
		report.ReadBytes = meter.used
		if meter.failed != nil {
			err = fmt.Errorf("member read: %w", meter.failed)
		}
		meter.mu.Unlock()
		if e := ctx.Err(); e != nil {
			err = e
		}
	}()
	c := check{ctx: ctx, driver: d, vol: vol, options: opts, report: &report, seen: make(map[f.Key]bool)}
	if err = c.run(); err != nil {
		return report, err
	}
	if d.Spec() != report.Driver {
		return report, fmt.Errorf("%w: driver identity changed", f.ErrCorrupt)
	}
	return report, nil
}

func (c *check) run() error {
	p, start, e := catalog.Prepare(c.ctx, c.driver, c.vol)
	if e != nil {
		return fmt.Errorf("probe: %w", e)
	}
	c.report.Probe = p
	again, e := c.driver.Probe(c.ctx, c.vol)
	if e != nil {
		return fmt.Errorf("repeat probe: %w", e)
	}
	if p != again {
		return fmt.Errorf("%w: inconsistent probe", f.ErrCorrupt)
	}
	result := Matched
	if !p.Matched {
		result = NotMatched
	} else if p.Unsupported != "" {
		result = Unsupported
	}
	if result != c.options.Expect {
		return fmt.Errorf("%w: probe was %s, expected %s", f.ErrCorrupt, result, c.options.Expect)
	}
	if result != Matched {
		return nil
	}
	if e = c.cancelled(); e != nil {
		return e
	}
	if e = c.pass(c.options.BatchSize, true, start); e != nil {
		return e
	}
	second := 1
	if c.options.BatchSize == 1 {
		second = 128
	}
	if e = c.pass(second, false, nil); e != nil {
		return e
	}
	if c.report.Verified != len(c.options.Digests) {
		return fmt.Errorf("%w: expected object missing", f.ErrCorrupt)
	}
	return nil
}

func (c *check) open() (f.Scanner, error) {
	if e := c.ctx.Err(); e != nil {
		return nil, e
	}
	s, e := c.driver.Open(c.ctx, c.vol, c.report.Probe)
	if e != nil {
		return nil, fmt.Errorf("open: %w", e)
	}
	if s == nil {
		return nil, fmt.Errorf("%w: nil scanner", f.ErrCorrupt)
	}
	return s, nil
}

func (c *check) cancelled() error {
	ctx, cancel := context.WithCancel(c.ctx)
	cancel()
	if _, e := c.driver.Probe(ctx, c.vol); !errors.Is(e, context.Canceled) {
		return fmt.Errorf("%w: Probe ignored cancellation", f.ErrCorrupt)
	}
	if pd, ok := c.driver.(f.PreparedDriver); ok {
		if _, _, e := pd.Prepare(ctx, c.vol); !errors.Is(e, context.Canceled) {
			return fmt.Errorf("%w: Prepare ignored cancellation", f.ErrCorrupt)
		}
		_, start, e := catalog.Prepare(c.ctx, c.driver, c.vol)
		if e != nil {
			return e
		}
		if start == nil {
			return f.ErrCorrupt
		}
		if _, e = start(ctx); !errors.Is(e, context.Canceled) {
			return fmt.Errorf("%w: prepared open ignored cancellation", f.ErrCorrupt)
		}
	}
	if _, e := c.driver.Open(ctx, c.vol, c.report.Probe); !errors.Is(e, context.Canceled) {
		return fmt.Errorf("%w: Open ignored cancellation", f.ErrCorrupt)
	}
	s, e := c.open()
	if e != nil {
		return e
	}
	if _, e = s.Next(ctx, 0, c.options.BatchSize); !errors.Is(e, context.Canceled) {
		return fmt.Errorf("%w: Next ignored cancellation", f.ErrCorrupt)
	}
	return nil
}

func (c *check) read(s f.Scanner, at uint64, limit int) (f.Batch, error) {
	if e := c.ctx.Err(); e != nil {
		return f.Batch{}, e
	}
	b, e := s.Next(c.ctx, at, limit)
	if e != nil {
		return f.Batch{}, e
	}
	return catalog.CopyBatch(c.report.Probe, at, limit, b)
}

func (c *check) pass(limit int, first bool, start f.StartScanner) error {
	var s f.Scanner
	var e error
	if start != nil {
		s, e = start(c.ctx)
		if e == nil && s == nil {
			return f.ErrCorrupt
		}
	} else {
		s, e = c.open()
	}
	if e != nil {
		return e
	}
	var cursor uint64
	count := 0
	for i := 0; i < c.options.MaxBatches; i++ {
		b, e := c.read(s, cursor, limit)
		if e != nil {
			return fmt.Errorf("cursor %d limit %d: %w", cursor, limit, e)
		}
		if first {
			c.report.Batches++
			c.report.Issues += len(b.Issues)
			again, err := c.open()
			if err != nil {
				return err
			}
			c.report.Reopens++
			copy, err := c.read(again, cursor, limit)
			if err != nil {
				return fmt.Errorf("replay cursor %d: %w", cursor, err)
			}
			if !reflect.DeepEqual(b, copy) {
				return fmt.Errorf("%w: replay changed at cursor %d", f.ErrCorrupt, cursor)
			}
		}
		for _, obj := range b.Objects {
			if e = c.ctx.Err(); e != nil {
				return e
			}
			if count >= c.options.MaxObjects {
				return f.ErrBudget
			}
			obj.Key.StorageVersion = ""
			data, err := json.Marshal(obj)
			if err != nil {
				return err
			}
			fingerprint := sha256.Sum256(data)
			if first {
				if c.seen[obj.Key] {
					return fmt.Errorf("%w: duplicate object key at cursor %d", f.ErrCorrupt, cursor)
				}
				c.seen[obj.Key] = true
				if err = c.object(obj); err != nil {
					return fmt.Errorf("object %d cursor %d: %w", count, cursor, err)
				}
				c.order = append(c.order, fingerprint)
				c.report.Objects++
			} else if count >= len(c.order) || fingerprint != c.order[count] {
				return fmt.Errorf("%w: object %d depends on batch size", f.ErrCorrupt, count)
			}
			count++
		}
		if b.Done {
			if count != len(c.order) {
				return fmt.Errorf("%w: enumeration length changed", f.ErrCorrupt)
			}
			return nil
		}
		cursor = b.Next
	}
	return fmt.Errorf("%w: batch limit", f.ErrBudget)
}

func (c *check) object(obj f.Object) error {
	var view f.View
	var e error
	if obj.Size > 0 {
		view, e = c.vol.MapObjectLimit("driver-test", obj, c.options.MaxExpanded)
		if e != nil {
			return e
		}
	}
	want, ok := c.options.Digests[obj.Key]
	if !ok {
		return nil
	}
	if obj.Fragment != nil || obj.Unresolved != "" {
		return fmt.Errorf("%w: incomplete object", f.ErrGap)
	}
	if obj.Size > c.options.MaxBodyBytes-c.report.VerifiedBytes {
		return f.ErrBudget
	}
	h := sha256.New()
	var pos int64
	if view != nil {
		e = view.Read(c.ctx, f.Span{Length: obj.Size}, func(p f.Piece) error {
			if e := c.ctx.Err(); e != nil {
				return e
			}
			if p.Offset != pos || !p.Span.Valid() || p.End() > obj.Size || int64(len(p.Bytes)) != p.Length {
				return f.ErrGap
			}
			switch p.State {
			case f.Data, f.Rebuilt, f.Decoded, f.Zero:
			default:
				return f.ErrGap
			}
			h.Write(p.Bytes)
			pos = p.End()
			return nil
		})
		if e != nil {
			return e
		}
	}
	if pos != obj.Size || hex.EncodeToString(h.Sum(nil)) != strings.ToLower(want) {
		return fmt.Errorf("%w: logical content differs", f.ErrCorrupt)
	}
	c.report.Verified++
	c.report.VerifiedBytes += pos
	return nil
}
