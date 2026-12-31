package cfb

import (
	"bytes"
	"context"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate/cells"
)

// FindWorkbook accepts exactly the checked compound document, without
// extra prefix or suffix bytes. Search only the root Workbook stream.
// Directory order, stream fragments and the BIFF sheet order can differ.
func FindWorkbook(ctx context.Context, data []byte, q *cells.Search) (cells.Report, error) {
	var empty cells.Report
	if e := ctx.Err(); e != nil {
		return empty, e
	}
	if q == nil || len(data) > cells.MaxBytes {
		return empty, c.ErrRange
	}
	if !Header(data) {
		return empty, cells.ErrWorkbook
	}
	n := int64(len(data))
	desc := c.ViewDescriptor{ID: "workbook", Read: c.Span{Length: n}}
	v, e := content.NewSource(bytes.NewReader(data), "input", desc, nil, 128<<10, 0)
	if e != nil {
		return empty, e
	}
	d := compound{ctx: ctx, view: v, limit: n}
	size, e := d.inspect(data[:76])
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if e != nil || size != n {
		return empty, cells.ErrWorkbook
	}
	stats, ok, e := d.queryWorkbook(q)
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if e != nil || !ok {
		return empty, cells.ErrWorkbook
	}
	return q.Complete("xls-biff8", stats.Sheets, stats.Cells)
}
