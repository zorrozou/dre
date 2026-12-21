package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"reflect"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/job"
	"github.com/zorrozou/dre/internal/layout/partition"
)

// resolveView runs only after authorization. Read the table first. Do not
// fingerprint, scan or export neighbouring partitions as part of a job.
func resolveView(ctx context.Context, v content.View, q c.Request) (content.View, *c.Layout, string, error) {
	if !q.LayoutOnly && q.Partition == 0 {
		id, e := fingerprint(ctx, v)
		return v, nil, id, e
	}
	layout, e := partition.Inspect(ctx, v, q.SectorSize, q.Partition)
	if e != nil {
		return nil, nil, "", e
	}
	b, e := json.Marshal(layout)
	if e != nil {
		return nil, nil, "", e
	}
	h := sha256.New()
	h.Write(b)
	if layout.Selected != nil {
		v, e = partition.Narrow(v, *layout.Selected)
		if e != nil {
			return nil, nil, "", e
		}
	}
	if layout.Selected != nil || q.FindVolumes {
		id, e := fingerprint(ctx, v)
		if e != nil {
			return nil, nil, "", e
		}
		h.Write([]byte(id))
	}
	return v, &layout, hex.EncodeToString(h.Sum(nil)), nil
}

func bindLayout(st *job.State, v content.View, l *c.Layout, resume bool) error {
	if !resume {
		st.Report.Layout = l
		st.Cursor = v.Descriptor().Read.Offset
		return nil
	}
	if !reflect.DeepEqual(l, st.Report.Layout) {
		return c.ErrIdentity
	}
	w := v.Descriptor().Read
	if st.Cursor < w.Offset || st.Cursor > w.End() {
		return c.ErrCorrupt
	}
	for _, g := range st.Markers.Groups {
		for _, markers := range [][]int64{g.Headers, g.Footers} {
			for _, pos := range markers {
				if pos < w.Offset || pos >= st.Cursor {
					return c.ErrCorrupt
				}
			}
		}
	}
	return nil
}
func layoutReportOnly(st *job.State) bool {
	return st.Report.Layout != nil && st.Report.Layout.Selected == nil
}

func intersectGaps(bound c.Span, gaps []c.Span) []c.Span {
	var inside []c.Span
	for _, g := range gaps {
		a, b := max(bound.Offset, g.Offset), min(bound.End(), g.End())
		if b > a {
			inside = append(inside, c.Span{Offset: a, Length: b - a})
		}
	}
	return inside
}
