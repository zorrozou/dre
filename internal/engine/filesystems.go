package engine

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"

	"github.com/zorrozou/dre/internal/catalog"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
	fs "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

func (x *run) filesystems(selected []driver.Filesystem) error {
	st := x.state
	q := st.Plan.Request
	if len(selected) == 0 {
		return nil
	}
	vol, err := catalog.Volume(x.view)
	if err != nil {
		return err
	}
	report := &st.Report
	memory := 0
	report.Summary.Status = "discovering"
	if len(report.Filesystems) > len(selected) {
		return c.ErrCorrupt
	}
	seen := make(map[string]bool, len(report.Candidates))
	for _, o := range report.Candidates {
		seen[o.ID] = true
	}
	for i, entry := range selected {
		if err = x.ctx.Err(); err != nil {
			return err
		}
		var start fs.StartScanner
		if i == len(report.Filesystems) {
			var coverage probeCoverage
			inputs, e := coverage.inputs(vol)
			if e != nil {
				return e
			}
			probe, first, e := catalog.Prepare(x.ctx, entry.Driver, inputs)
			start = first
			if e != nil {
				return fmt.Errorf("%s probe: %w", entry.Spec.Name, e)
			}
			p := c.Progress{Driver: entry.Spec, Probe: probe, Status: "scanning", Issues: coverage.finish(probe.Matched)}
			if !probe.Matched {
				p.Status = "not_matched"
			} else if probe.Unsupported != "" {
				p.Status = "unsupported"
			}
			report.Filesystems = append(report.Filesystems, p)
			if !q.ListOnly {
				if e = x.save("probe"); e != nil {
					return e
				}
			}
		}
		p := &report.Filesystems[i]
		_, guard := entry.Driver.(u.CarveGuard)
		if guard && (!q.FreeCarvesOnly || p.Objects != 0 || p.Replay != nil) {
			return c.ErrCorrupt
		}
		if p.Driver != entry.Spec {
			return c.ErrCorrupt
		}
		switch p.Status {
		case "not_matched", "unsupported", "completed", "partial":
			continue
		case "scanning":
		default:
			return c.ErrCorrupt
		}
		var scanner fs.Scanner
		var e error
		if start != nil {
			if e = x.ctx.Err(); e != nil {
				return e
			}
			if e = x.file.Check(); e != nil {
				return e
			}
			scanner, e = start(x.ctx)
			start = nil
		} else {
			scanner, e = entry.Driver.Open(x.ctx, vol, p.Probe)
		}
		if e != nil {
			return fmt.Errorf("%s open: %w", entry.Spec.Name, e)
		}
		if scanner == nil {
			return c.ErrCorrupt
		}
		var covered catalog.FragmentCoverage
		for {
			if e = x.ctx.Err(); e != nil {
				return e
			}
			if p.Batches >= 1<<20 {
				return c.ErrBudget
			}
			limit := min(128, max(1, q.Budget.Candidates-len(report.Candidates)))
			batch, e := scanner.Next(x.ctx, p.Cursor, limit)
			if e != nil {
				return fmt.Errorf("%s cursor %d: %w", entry.Spec.Name, p.Cursor, e)
			}
			batch, e = catalog.CopyBatch(p.Probe, p.Cursor, limit, batch)
			if e != nil {
				return fmt.Errorf("%s cursor %d: %w", entry.Spec.Name, p.Cursor, e)
			}
			if guard && (len(batch.Objects) > 0 || batch.Replay != nil) {
				return c.ErrCorrupt
			}
			if opt, ok := entry.Driver.(fs.ReplayCatalogDriver); ok && opt.ReplayCatalogOnly() {
				if !q.ListOnly || p.Batches != 0 || len(batch.Objects) != 0 || !batch.Done || batch.Next != 0 || batch.Replay == nil && len(batch.Issues) == 0 {
					return c.ErrCorrupt
				}
				p.Replay = batch.Replay
			} else if batch.Replay != nil {
				return c.ErrCorrupt
			}
			for _, obj := range batch.Objects {
				if obj.Status == fs.Live && !q.IncludeLive {
					continue
				}
				obj.Key.StorageVersion = x.storageVersion
				removed, repeated, duplicate, e := covered.RestrictRepeated(x.ctx, entry.Spec.Name, p.Probe, report.Candidates, &obj, q.NoDedup)
				if e != nil {
					return e
				}
				if removed > math.MaxInt64-p.SuppressedBytes {
					return c.ErrBudget
				}
				p.SuppressedBytes += removed
				if repeated > 0 {
					if repeated > math.MaxInt64-p.RepeatedBytes {
						return c.ErrBudget
					}
					p.RepeatedFragments++
					p.RepeatedBytes += repeated
				}
				if duplicate {
					p.SuppressedFragments++
					continue
				}
				if len(report.Candidates) >= q.Budget.Candidates {
					return limitMatches
				}
				a, e := catalog.File(x.ctx, vol, q, entry.Spec.Name, p.Probe, obj)
				if e != nil {
					return fmt.Errorf("%s object: %w", entry.Spec.Name, e)
				}
				if seen[a.ID] {
					return fmt.Errorf("%w: duplicate object key in %s", c.ErrCorrupt, entry.Spec.Name)
				}
				seen[a.ID] = true
				if a.Disposition == "withheld" {
					report.Summary.Withheld++
				}
				if q.ListOnly {
					raw, e := json.Marshal(a)
					if e != nil {
						return e
					}
					memory += len(raw)
					if memory > q.Budget.CheckpointLimit() {
						return limitState
					}
				}
				report.Candidates = append(report.Candidates, a)
				p.Objects++
			}
			if len(batch.Issues) > 0 {
				count := min(len(batch.Issues), max(0, 256-len(p.Issues)))
				p.Issues = append(p.Issues, slices.Clone(batch.Issues[:count])...)
			}
			p.Cursor = batch.Next
			p.Batches++
			if batch.Done {
				p.Status = "completed"
				if len(p.Issues) > 0 {
					p.Status = "partial"
				}
			}
			if e = x.file.Check(); e != nil {
				return e
			}
			if q.ListOnly {
				// A preview is built in memory. This event may interrupt it but
				// cannot publish a partial enumeration as a reusable index.
				if e = x.event("listing-batch"); e != nil {
					return e
				}
			} else {
				if e = x.save("filesystem-batch"); e != nil {
					return e
				}
			}
			if batch.Done {
				break
			}
		}
	}
	return nil
}
