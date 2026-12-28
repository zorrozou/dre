package engine

import (
	"reflect"

	"github.com/zorrozou/dre/internal/catalog"
	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// A survey is an inventory, never an implicit fallback to recovery. Keep
// rows private until all headers have been checked and the input rechecked.
func (x *run) probeBackups() error {
	st := x.state
	q, r := st.Plan.Request, &st.Report
	s := &r.Summary
	if st.Phase != "scan" && st.Phase != "done" || r.MD != nil || r.LVM != nil || r.Allocation != nil ||
		len(r.Candidates) != 0 || len(r.Receipts) != 0 || len(r.Filesystems) != 0 || len(r.Volumes) != 0 ||
		s.Written != 0 || st.Pending != nil || st.Staging != nil || st.Cleanup != "" || s.BackupSurvey == nil {
		return c.ErrCorrupt
	}
	var rows []f.BackupLayout
	survey := &c.BackupSurvey{}
	if !layoutReportOnly(st) {
		formats, systems, e := x.registry.Resolve(q.Drivers)
		if e != nil {
			return e
		}
		if len(formats) != 0 || len(systems) != 1 {
			return c.ErrCorrupt
		}
		d, ok := systems[0].Driver.(f.BackupProber)
		if !ok {
			return c.ErrIdentity
		}
		v, e := catalog.Volume(x.view)
		if e != nil {
			return e
		}
		rows, e = f.SurveyBackups(x.ctx, d, v, q.Budget.Candidates)
		if e != nil {
			return e
		}
		survey.Complete = len(x.losses) == 0 && (r.Layout == nil || r.Layout.Status == "consistent")
		survey.Layouts = len(rows)
		for _, row := range rows {
			survey.Copies += len(row.Copies)
			switch row.Status {
			case "corroborated":
				survey.Corroborated++
			case "conflict":
				survey.Conflicts++
			}
		}
	}
	if e := x.ctx.Err(); e != nil {
		return e
	}
	if e := x.file.Check(); e != nil {
		return e
	}
	if st.Phase == "done" && (!reflect.DeepEqual(s.BackupSurvey, survey) || !reflect.DeepEqual(r.BackupLayouts, rows)) {
		return c.ErrIdentity
	}
	if e := x.event("backup-survey"); e != nil {
		return e
	}
	if e := x.ctx.Err(); e != nil {
		return e
	}
	if e := x.file.Check(); e != nil {
		return e
	}
	s.BackupSurvey = survey
	r.BackupLayouts = rows
	s.Status = "completed"
	if !survey.Complete || survey.Conflicts != 0 {
		s.Status = "partial"
	}
	st.Phase = "done"
	return x.save("done")
}
