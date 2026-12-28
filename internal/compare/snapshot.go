package compare

import (
	"context"
	"math"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/job"
)

// Snapshot checks ordinary deliveries using the same logic as Build, while
// keeping block exports and their indexes in a separate accounting domain.
// Neither side effects nor new claims about the actual output files.
func Snapshot(ctx context.Context, st *job.State) ([]Delivery, Totals, error) {
	var zero Totals
	if err := ctx.Err(); err != nil {
		return nil, zero, err
	}
	r, q := st.Report, st.Plan.Request
	s := r.Summary
	done := st.Phase == "done"
	if !st.ValidTrimState() || !st.ValidPreviewState() || s.Candidates != len(r.Candidates) || s.Delivered != len(r.Receipts) || s.RawWritten < 0 || s.Written < s.RawWritten ||
		s.ListOnly && (len(r.Receipts) > 0 || r.RawFragments != nil) || done && s.ListOnly != q.ListOnly ||
		!rawReceipts(r.RawFragments, q.RawBlockSize, s, done && !q.ReportOnly) {
		return nil, zero, c.ErrCorrupt
	}
	// Work on local value copies. Never alter the checkpoint or change the
	// stricter final-job requirements of the comparison API.
	r.RawFragments = nil
	r.Summary.Written -= s.RawWritten
	q.RawBlockSize = 0
	entries, t, err := inspect(ctx, r, q, !done || q.ListOnly || q.ReportOnly)
	if err != nil {
		return nil, zero, err
	}
	rows := make([]Delivery, len(r.Candidates))
	for i := range r.Candidates {
		if err := ctx.Err(); err != nil {
			return nil, zero, err
		}
		x := &r.Candidates[i]
		if x.Readable < 0 || x.Readable > x.Region.Length || x.AssumedZero < 0 || x.AssumedZero > x.Region.Length-x.Readable ||
			q.ListOnly && (x.Grade != "listed" || x.Disposition != "listed" || x.Readable != 0) {
			return nil, zero, c.ErrCorrupt
		}
		e := entries[x.ID]
		if x.CheckedSHA256 != "" && len(e.receipts) > 0 && (len(e.receipts) != 1 || !job.ValidID(x.CheckedSHA256) || x.CheckedSHA256 != e.receipts[0].SHA256) {
			return nil, zero, c.ErrCorrupt
		}
		rows[i] = e.delivery
	}
	return rows, t, nil
}

func rawReceipts(a *c.RawReport, block int64, s c.Summary, done bool) bool {
	if a == nil {
		return s.RawFiles == 0 && s.RawWritten == 0
	}
	if block <= 0 || a.BlockSize != block || s.RawFiles != len(a.Receipts) || a.PartialBytes < 0 {
		return false
	}
	type item struct {
		id, file string
		size     int64
	}
	want := []item{{"raw-data", c.RawDataFile, a.DataBytes}, {"raw-index", c.RawIndexFile, a.IndexBytes}}
	if a.PartialBytes > 0 {
		want = append(want, item{"raw-parts", c.RawPartFile, a.PartialBytes})
	}
	want = append(want, item{"raw-map", c.RawMapFile, a.MapBytes})
	if s.RawFiles > len(want) || done && s.RawFiles != len(want) {
		return false
	}
	var written int64
	for i, r := range a.Receipts {
		w := want[i]
		if w.size < 0 || w.size > math.MaxInt64-written || !r.Verified || !job.ValidID(r.SHA256) || r.File != w.file || r.CandidateID != w.id ||
			r.Logical != (c.Span{Length: w.size}) || r.AssumedZero != 0 {
			return false
		}
		written += w.size
	}
	return written == s.RawWritten
}
