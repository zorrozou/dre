package audit

import (
	"context"
	"errors"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/policy"
	"github.com/zorrozou/dre/pkg/filecheck"
)

const MaxWorkbookBatch = 64

// MaxRead counts every requested copy. MaxExpanded covers all distinct
// ZIP payloads. Query.Limit bounds returned positions across all groups.
type WorkbookBatchOptions struct {
	Snapshot     string                  `json:"snapshot"`
	CandidateIDs []string                `json:"candidate_ids"`
	MaxRead      int64                   `json:"max_read"`
	MaxExpanded  int64                   `json:"max_expanded"`
	Query        filecheck.WorkbookQuery `json:"query"`
}

// WorkbookLocations omits the file identity already given by its group.
type WorkbookLocations struct {
	Format       string                  `json:"format"`
	Sheets       int                     `json:"sheets"`
	HiddenSheets int                     `json:"hidden_sheets"`
	Cells        int                     `json:"cells"`
	TextCells    int                     `json:"text_cells"`
	Matches      int                     `json:"matches"`
	Truncated    bool                    `json:"truncated"`
	Hits         []filecheck.WorkbookHit `json:"hits,omitempty"`
}

// Groups follow the first occurrence in the caller's explicit order.
// Unsupported includes damaged, ambiguous and unrecognized formats.
type WorkbookGroup struct {
	CandidateIDs []string           `json:"candidate_ids"`
	SHA256       string             `json:"sha256"`
	Bytes        int64              `json:"bytes"`
	Status       string             `json:"status"`
	Workbook     *WorkbookLocations `json:"workbook,omitempty"`
}

type WorkbookBatchResult struct {
	JobID         string          `json:"job_id"`
	Snapshot      string          `json:"snapshot"`
	Checked       int             `json:"checked"`
	Distinct      int             `json:"distinct"`
	Searched      int             `json:"searched"`
	Unsupported   int             `json:"unsupported"`
	ReadBytes     int64           `json:"read_bytes"`
	ExpandedBytes int64           `json:"expanded_bytes"`
	Matches       int64           `json:"matches"`
	Returned      int             `json:"returned"`
	Truncated     bool            `json:"truncated"`
	Groups        []WorkbookGroup `json:"groups"`
}

type workbookBatch struct {
	q      *c.Request
	ids    []string
	groups []WorkbookGroup
	data   [][]byte
	total  int64
}

func (b *workbookBatch) pick(ctx context.Context, r *c.Report, limit int64) (map[int][]byte, error) {
	indexes, e := resolveWorkbooks(ctx, r, b.q, b.ids, b.q.MaxRecord, limit)
	if e != nil {
		return nil, e
	}
	type key struct {
		hash string
		n    int64
	}
	seen := make(map[key]int, len(indexes))
	picked := make(map[int][]byte, len(indexes))
	for _, index := range indexes {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		rec := &r.Receipts[index]
		k := key{rec.SHA256, rec.Logical.Length}
		b.total += k.n
		pos, ok := seen[k]
		if !ok {
			pos = len(b.groups)
			seen[k] = pos
			b.groups = append(b.groups, WorkbookGroup{SHA256: k.hash, Bytes: k.n})
			raw := make([]byte, k.n)
			b.data = append(b.data, raw)
			picked[index] = raw
		} else {
			// Still hash the complete delivery, even for a repeated digest.
			picked[index] = nil
		}
		item := &b.groups[pos]
		item.CandidateIDs = append(item.CandidateIDs, rec.CandidateID)
	}
	return picked, nil
}

func FindWorkbooks(ctx context.Context, p c.PlanSpec, g c.Grant, opt WorkbookBatchOptions) (WorkbookBatchResult, error) {
	var empty WorkbookBatchResult
	if e := ctx.Err(); e != nil {
		return empty, e
	}
	n := len(opt.CandidateIDs)
	if n == 0 || n > MaxWorkbookBatch || opt.MaxRead < 1 || opt.MaxRead > filecheck.MaxWorkbookBytes || opt.MaxExpanded < 1 || opt.MaxExpanded > filecheck.MaxWorkbookBytes || !opt.Query.Valid() {
		return empty, c.ErrRange
	}
	q := &p.Request
	if !policy.BoundPlan(p, g) || q.MaxRecord < 1 || q.MaxExpanded < 1 {
		return empty, c.ErrGrant
	}
	batch := workbookBatch{q: q, ids: opt.CandidateIDs}
	check, e := reviewPicked(ctx, p, g, Options{Snapshot: opt.Snapshot, Limit: n, MaxBytes: opt.MaxRead}, batch.pick)
	if e != nil {
		return empty, e
	}
	if check.Checked != n || check.Matched != n || check.ByKind["ordinary"] != n || check.ReadBytes != batch.total {
		return empty, c.ErrIdentity
	}
	result := WorkbookBatchResult{JobID: p.ID, Snapshot: opt.Snapshot, Checked: n, Distinct: len(batch.groups), ReadBytes: check.ReadBytes, Groups: batch.groups}
	expanded := min(q.MaxExpanded, opt.MaxExpanded)
	budget := filecheck.WorkbookBudget{Remaining: expanded}
	left := opt.Query.Limit
	for i := range result.Groups {
		group := &result.Groups[i]
		query := opt.Query
		// Continue counting and validating after the last requested position.
		query.Limit = max(left, 1)
		report, err := budget.Search(ctx, batch.data[i], query)
		batch.data[i] = nil
		if errors.Is(err, filecheck.ErrWorkbook) {
			group.Status = "unsupported"
			result.Unsupported++
			continue
		}
		if err != nil {
			return empty, err
		}
		if report.SHA256 != group.SHA256 || report.Bytes != group.Bytes {
			return empty, c.ErrIdentity
		}
		if left == 0 {
			report.Hits = nil
			report.Truncated = report.Matches > 0
		}
		left -= len(report.Hits)
		result.Returned += len(report.Hits)
		result.Matches += int64(report.Matches)
		result.Searched++
		group.Status = "searched"
		group.Workbook = &WorkbookLocations{
			Format: report.Format, Sheets: report.Sheets, HiddenSheets: report.HiddenSheets,
			Cells: report.Cells, TextCells: report.TextCells, Matches: report.Matches,
			Truncated: report.Truncated, Hits: report.Hits,
		}
	}
	if e := ctx.Err(); e != nil {
		return empty, e
	}
	result.ExpandedBytes = expanded - budget.Remaining
	result.Truncated = result.Matches > int64(result.Returned)
	return result, nil
}
