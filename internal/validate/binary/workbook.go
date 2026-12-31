package binary

import (
	"bytes"
	"context"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate/cells"
)

// FindWorkbook accepts one entire ZIP workbook only. A nested archive,
// a valid prefix or competing terminal records do not qualify. Reuse the
// normal directory checks and verify every payload before publishing.
func FindWorkbook(ctx context.Context, b []byte, query *cells.Search, remaining *int64) (cells.Report, error) {
	var empty cells.Report
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if query == nil || len(b) > cells.MaxBytes || remaining == nil || *remaining < 0 || *remaining > cells.MaxBytes {
		return empty, c.ErrRange
	}
	end := -1
	for i := len(b) - 22; i >= 0 && i >= len(b)-22-65535; i-- {
		if b[i] == 'P' && ZIPEndHeader(b[i:]) && i+22+int(le.Uint16(b[i+20:])) == len(b) {
			if end != -1 {
				return empty, cells.ErrWorkbook
			}
			end = i
		}
	}
	if end < 0 {
		return empty, cells.ErrWorkbook
	}
	n := int64(len(b))
	desc := c.ViewDescriptor{ID: "workbook", Read: c.Span{Length: n}}
	v, e := content.NewSource(bytes.NewReader(b), "input", desc, nil, 128<<10, 0)
	if e != nil {
		return empty, e
	}
	q := c.Request{MaxRecord: n, MaxExpanded: *remaining}
	find := workbookSearch{query: query, remaining: remaining}
	hits, e := zipEndWithSearch(ctx, v, int64(end), q, nil, &find)
	if e != nil {
		return empty, e
	}
	if len(hits) != 1 {
		return empty, cells.ErrWorkbook
	}
	h := hits[0]
	if h.Result != "passed" || h.End != n || h.Back != int64(end) || h.Codec != "zip-xlsx" && h.Codec != "zip64-xlsx" {
		return empty, cells.ErrWorkbook
	}
	return query.Complete(h.Codec, find.sheets, find.cells)
}

type workbookSearch struct {
	remaining     *int64
	query         *cells.Search
	sheets, cells int
}
