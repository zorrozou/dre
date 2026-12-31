package filecheck

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"

	c "github.com/zorrozou/dre/internal/contracts"
	bin "github.com/zorrozou/dre/internal/validate/binary"
	"github.com/zorrozou/dre/internal/validate/cells"
	"github.com/zorrozou/dre/internal/validate/cfb"
)

const (
	MaxWorkbookBytes = cells.MaxBytes
	MaxWorkbookHits  = cells.MaxHits
	MaxWorkbookText  = cells.MaxText
)

// ErrWorkbook includes unsupported, ambiguous, damaged and incomplete input.
// Callers must distinguish this from a valid report with zero matches.
var ErrWorkbook = cells.ErrWorkbook

type WorkbookQuery = cells.Query
type WorkbookHit = cells.Hit
type WorkbookReport = cells.Report

// SearchWorkbook queries one complete, caller-authorized workbook. Keep
// the slice stable until return. Use the returned whole-file SHA-256 to
// compare with the expected receipt. The XLSX profile searches only shared
// and inline text in visible worksheets, including hidden rows and columns.
// BIFF8 supports plain shared strings with the same sheet policy.
// No formulas are run or matched. This is a stored-text search, without
// case folding, Unicode normalization, formatting or date conversion.
// Use a nonempty UTF-8 term up to MaxWorkbookText bytes and a limit from
// 1 through MaxWorkbookHits. On any error the returned report is empty.
func SearchWorkbook(ctx context.Context, data []byte, q WorkbookQuery) (WorkbookReport, error) {
	return SearchWorkbookBounded(ctx, data, q, MaxWorkbookBytes)
}

// SearchWorkbookBounded additionally caps the sum of all expanded ZIP
// members, including non-worksheet parts. Supply a positive value up to
// MaxWorkbookBytes. Uncompressed BIFF8 has no ZIP expansion.
func SearchWorkbookBounded(ctx context.Context, data []byte, q WorkbookQuery, maxExpanded int64) (WorkbookReport, error) {
	var empty WorkbookReport
	if e := ctx.Err(); e != nil {
		return empty, e
	}
	if maxExpanded <= 0 || maxExpanded > MaxWorkbookBytes {
		return empty, c.ErrRange
	}
	budget := WorkbookBudget{Remaining: maxExpanded}
	return budget.Search(ctx, data, q)
}

// WorkbookBudget shares a ZIP expansion allowance across serial queries.
// Initialize Remaining in [0, MaxWorkbookBytes]. Payload validation
// reserves all declared member sizes even if a later check fails. BIFF8
// uses none. The allowance does not bound compressed input or memory.
type WorkbookBudget struct{ Remaining int64 }

// Search has the same query semantics as SearchWorkbook. A zero allowance
// still permits BIFF8. A budget must not be shared by concurrent callers.
func (b *WorkbookBudget) Search(ctx context.Context, data []byte, q WorkbookQuery) (WorkbookReport, error) {
	var empty WorkbookReport
	if e := ctx.Err(); e != nil {
		return empty, e
	}
	if b == nil || b.Remaining < 0 || b.Remaining > MaxWorkbookBytes {
		return empty, c.ErrRange
	}
	m, e := cells.New(q)
	if e != nil {
		return empty, e
	}
	if len(data) > MaxWorkbookBytes {
		return empty, c.ErrBudget
	}
	var r WorkbookReport
	if bytes.HasPrefix(data, []byte(cfb.Magic)) {
		r, e = cfb.FindWorkbook(ctx, data, m)
	} else {
		r, e = bin.FindWorkbook(ctx, data, m, &b.Remaining)
	}
	if e != nil {
		return empty, e
	}
	if e = ctx.Err(); e != nil {
		return empty, e
	}
	sum := sha256.Sum256(data)
	r.SHA256 = hex.EncodeToString(sum[:])
	r.Bytes = int64(len(data))
	if e = ctx.Err(); e != nil {
		return empty, e
	}
	return r, nil
}
