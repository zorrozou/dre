package job

import c "github.com/zorrozou/dre/internal/contracts"

// ScanCheckpoint describes only durable work. A time-limited attempt may
// have reached the last input byte while most headers remain unchecked.
func (st *State) ScanCheckpoint(expired bool) *c.ScanProgress {
	seconds := st.Plan.Request.Budget.ScanSeconds
	if seconds == 0 || st.Report.Layout != nil && st.Report.Layout.Selected == nil {
		return nil
	}
	return &c.ScanProgress{
		Seconds: seconds, Phase: st.Phase, TimedOut: expired, NextOffset: st.Cursor,
		Headers: st.Markers.Headers(), Checked: st.Checked,
	}
}

func (st *State) validScanCheckpoint() bool {
	s := st.Report.Summary
	p := s.ScanProgress
	want := st.ScanCheckpoint(p != nil && p.TimedOut)
	if p == nil || want == nil {
		return p == want
	}
	if p.Seconds < 1 || *p != *want {
		return false
	}
	if p.TimedOut && (s.Status != "budget_exhausted" || (st.Phase != "scan" && st.Phase != "validate") || s.Delivered != 0 || s.Written != 0 || len(st.Report.Receipts) > 0 || st.Pending != nil || st.Staging != nil) {
		return false
	}
	w := st.Plan.Request.Read
	if layout := st.Report.Layout; layout != nil {
		if layout.Selected.Available == nil || !w.Contains(*layout.Selected.Available) {
			return false
		}
		w = *layout.Selected.Available
	}
	if s.CarveSelection != nil {
		if !w.Contains(s.CarveSelection.Discovery) {
			return false
		}
		w = s.CarveSelection.Discovery
	}
	if !w.Valid() || st.Cursor < w.Offset || st.Cursor > w.End() || s.Scanned != st.Cursor-w.Offset || s.Unscanned != w.End()-st.Cursor {
		return false
	}
	switch st.Phase {
	case "scan":
		return st.Checked == 0
	case "validate":
		return st.Cursor == w.End()
	case "filesystem", "streams", "export", "done":
		return st.Cursor == w.End() && p.Headers == p.Checked
	default:
		return false
	}
}
