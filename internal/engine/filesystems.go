package engine

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"

	"github.com/zorrozou/dre/internal/catalog"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
	"github.com/zorrozou/dre/internal/job"
	fs "github.com/zorrozou/dre/pkg/fsdriver"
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
		if i == len(report.Filesystems) {
			probe, e := entry.Driver.Probe(x.ctx, vol)
			if e != nil {
				return fmt.Errorf("%s probe: %w", entry.Spec.Name, e)
			}
			if probe.Matched && probe.VolumeID == "" || probe.BlockSize < 0 || !fs.ValidText(probe.VolumeID, 1024) || !fs.ValidText(probe.Reason, 2048) || !fs.ValidText(probe.Unsupported, 2048) {
				return c.ErrCorrupt
			}
			p := c.Progress{Driver: entry.Spec, Probe: probe, Status: "scanning"}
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
		scanner, e := entry.Driver.Open(x.ctx, vol, p.Probe)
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
			if len(batch.Objects) > limit || len(batch.Issues) > 128 {
				return c.ErrBudget
			}
			if !batch.Done && batch.Next <= p.Cursor {
				return fmt.Errorf("%w: non-advancing %s cursor", c.ErrCorrupt, entry.Spec.Name)
			}
			if batch.Done && batch.Next == 0 {
				batch.Next = p.Cursor
			}
			if batch.Next < p.Cursor {
				return c.ErrCorrupt
			}
			// Detach driver-owned buffers before persisting or passing control back.
			encoded, e := json.Marshal(batch)
			if e != nil {
				return e
			}
			if len(encoded) > 16<<20 {
				return c.ErrBudget
			}
			batch = fs.Batch{}
			if e = json.Unmarshal(encoded, &batch); e != nil {
				return e
			}
			for _, obj := range batch.Objects {
				if obj.Status == fs.Live && !q.IncludeLive {
					continue
				}
				obj.Key.StorageVersion = x.storageVersion
				removed, duplicate, e := covered.Restrict(x.ctx, entry.Spec.Name, p.Probe, report.Candidates, &obj)
				if e != nil {
					return e
				}
				if removed > math.MaxInt64-p.SuppressedBytes {
					return c.ErrBudget
				}
				p.SuppressedBytes += removed
				if duplicate {
					p.SuppressedFragments++
					continue
				}
				if len(report.Candidates) >= q.Budget.Candidates {
					return c.ErrBudget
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
					if memory > job.MaxState {
						return c.ErrBudget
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
			if !q.ListOnly {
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
