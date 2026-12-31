package dre

import (
	"context"
	"reflect"
)

// MaxDirectoryEntries bounds the fanout of one evidence query, not the
// number of observations allowed in a saved inspection.
const MaxDirectoryEntries = 64

// DirectoryEntryBatch explains a bounded sequence against a single
// checkpoint. Items preserve input order. Tables have first-use order.
type DirectoryEntryBatch struct {
	JobID          string               `json:"job_id"`
	Snapshot       string               `json:"snapshot"`
	Status         string               `json:"status"`
	Driver         string               `json:"driver"`
	DriverVersion  string               `json:"driver_version"`
	Partition      int                  `json:"partition,omitempty"`
	DiagnosticOnly bool                 `json:"diagnostic_only"`
	Pages          []DirectoryBatchPage `json:"pages"`
	Ancestors      []DirectoryAncestor  `json:"ancestors"`
	Items          []DirectoryBatchItem `json:"items"`
}

// DirectoryBatchPage retains its original checkpoint page number.
// Join Entry.Page by PageRef, not by the position in this smaller table.
type DirectoryBatchPage struct {
	PageRef int `json:"page_ref"`
	DirectoryWitness
}

// DirectoryBatchItem keeps distinct observations even when they share a
// displayed path. AncestorIndexes address this response's Ancestors slice,
// nearest parent first. All other references use the original checkpoint.
type DirectoryBatchItem struct {
	EntryRef        int            `json:"entry_ref"`
	Entry           DirectoryEntry `json:"entry"`
	Observations    int            `json:"observations"`
	DisplayPath     string         `json:"display_path"`
	Chain           string         `json:"chain"`
	Stop            string         `json:"stop"`
	StopObject      string         `json:"stop_object,omitempty"`
	AncestorIndexes []int          `json:"ancestor_indexes"`
}

func validateEntryRefs(refs []int) error {
	if len(refs) == 0 || len(refs) > MaxDirectoryEntries {
		return ErrRange
	}
	seen := make(map[int]bool, len(refs))
	for _, i := range refs {
		if i < 0 || i >= 32768 || seen[i] {
			return ErrRange
		}
		seen[i] = true
	}
	return nil
}

// QueryDirectoryEntries reads one pinned snapshot and resolves its tree
// once. A missing or duplicate observation invalidates the entire request.
func QueryDirectoryEntries(ctx context.Context, work, id, pin string, refs []int) (DirectoryEntryBatch, error) {
	return defaultEngine().QueryDirectoryEntries(ctx, work, id, pin, refs)
}

// QueryDirectoryEntries supports the inspectors registered with e.
func (e *Engine) QueryDirectoryEntries(ctx context.Context, work, id, pin string, refs []int) (DirectoryEntryBatch, error) {
	var empty DirectoryEntryBatch
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if pin == "" || validateEntryRefs(refs) != nil {
		return empty, ErrRange
	}
	r, seal, err := e.readDirectorySnapshot(ctx, work, id, pin)
	if err != nil {
		return empty, err
	}
	return directoryBatch(ctx, r, seal, refs)
}

func directoryBatch(ctx context.Context, r Report, seal string, refs []int) (DirectoryEntryBatch, error) {
	var empty DirectoryEntryBatch
	rows, err := explainDirectoryEntries(ctx, r, refs)
	if err != nil {
		return empty, err
	}
	first := rows[0]
	out := DirectoryEntryBatch{JobID: first.JobID, Status: first.Status, Snapshot: seal, Driver: first.Driver, DriverVersion: first.DriverVersion,
		Partition: first.Partition, DiagnosticOnly: true}
	pages := make(map[int]bool)
	owners := make(map[string]int)
	for _, t := range rows {
		if err := ctx.Err(); err != nil {
			return empty, err
		}
		if i := t.Entry.Page; !pages[i] {
			pages[i] = true
			out.Pages = append(out.Pages, DirectoryBatchPage{PageRef: i, DirectoryWitness: t.Page})
		}
		item := DirectoryBatchItem{EntryRef: t.EntryRef, Entry: t.Entry, Observations: t.Observations, DisplayPath: t.DisplayPath,
			Chain: t.Chain, Stop: t.Stop, StopObject: t.StopObject, AncestorIndexes: make([]int, 0, len(t.Ancestors))}
		for _, a := range t.Ancestors {
			ix, ok := owners[a.Object]
			if !ok {
				ix = len(out.Ancestors)
				owners[a.Object] = ix
				out.Ancestors = append(out.Ancestors, a)
			} else if !reflect.DeepEqual(out.Ancestors[ix], a) {
				// In one resolved tree a conflict must already be represented by
				// a single conflict label. Never select one of two differing owners.
				return empty, ErrCorrupt
			}
			item.AncestorIndexes = append(item.AncestorIndexes, ix)
		}
		out.Items = append(out.Items, item)
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	return out, nil
}
