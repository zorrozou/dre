package job

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"strings"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/safefs"
)

// BindTrim records a compact commitment to the ordered plan computed
// from the source. All entries are checked against it when delivery ends.
func trimSeal(items []c.Receipt) string {
	h := sha256.New()
	enc := json.NewEncoder(h)
	for _, r := range items {
		if enc.Encode(r) != nil {
			return ""
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (st *State) BindTrim(items []c.Receipt) error {
	if !st.Plan.Request.Trim || st.Plan.Request.ReportOnly {
		return c.ErrGrant
	}
	seal := trimSeal(items)
	if seal == "" || st.TrimSeal != "" && (seal != st.TrimSeal || len(items) != st.TrimCount) {
		return c.ErrIdentity
	}
	st.TrimSeal = seal
	st.TrimCount = len(items)
	return nil
}

// ValidTrimState checks derivative receipts without opening the output.
// A saved interval never confers authority to re-read or publish it.
func (st *State) ValidTrimState() bool {
	q, r := st.Plan.Request, &st.Report
	s := r.Summary
	if s.TrimFiles != len(r.Trimmed) || s.TrimWritten < 0 || s.TrimWritten > s.Written || s.RawWritten < 0 || s.RawWritten > s.Written-s.TrimWritten {
		return false
	}
	if p := s.Preview; p != nil {
		if p.TrimFiles < 0 || p.TrimFiles > p.Files || p.TrimWritten < 0 || p.TrimWritten > p.Written || p.RawWritten < 0 || p.RawWritten > p.Written-p.TrimWritten || p.AssumedZero > p.Written-p.RawWritten-p.TrimWritten ||
			(p.TrimFiles == 0) != (p.TrimWritten == 0) || !q.Trim && p.TrimFiles > 0 {
			return false
		}
	}
	var pending *c.Receipt
	if st.Pending != nil && strings.HasSuffix(st.Pending.Receipt.File, ".trimmed") {
		pending = &st.Pending.Receipt
	}
	if st.Staging != nil && strings.HasSuffix(st.Staging.File, ".trimmed") && (!q.Trim || q.ReportOnly || q.ListOnly) {
		return false
	}
	if !q.Trim || q.ReportOnly || q.ListOnly {
		return st.TrimSeal == "" && st.TrimCount == 0 && pending == nil && len(r.Trimmed) == 0 && s.TrimWritten == 0
	}
	if st.TrimSeal == "" {
		return st.TrimCount == 0 && len(r.Trimmed) == 0 && s.TrimWritten == 0 && pending == nil && st.Staging == nil && st.Pending == nil && len(r.Receipts) == 0 && (st.Phase != "done" || r.Layout != nil && r.Layout.Selected == nil)
	}
	if !ValidID(st.TrimSeal) || st.TrimCount < len(r.Trimmed) || st.TrimCount == len(r.Trimmed) && pending != nil || st.Phase == "done" && st.TrimCount != len(r.Trimmed) {
		return false
	}
	if st.TrimCount == len(r.Trimmed) && trimSeal(r.Trimmed) != st.TrimSeal {
		return false
	}
	if len(r.Trimmed) == 0 && pending == nil {
		return s.TrimWritten == 0
	}
	if st.Phase != "done" && st.Phase != "export" || len(r.Trimmed) > len(r.Receipts) {
		return false
	}
	next := 0
	check := func(v c.Receipt, verified bool) bool {
		if v.Verified != verified || v.AssumedZero != 0 || !safefs.DeliveryName(v.File) || !ValidID(v.SHA256) || !v.Logical.Valid() {
			return false
		}
		for next < len(r.Receipts) {
			base := r.Receipts[next]
			next++
			if base.File+".trimmed" != v.File {
				continue
			}
			return base.Verified && base.AssumedZero == 0 && base.CandidateID == v.CandidateID && base.Logical.Contains(v.Logical) && ValidID(base.SHA256) &&
				(base.Logical != v.Logical || base.SHA256 == v.SHA256)
		}
		return false
	}
	var written int64
	for _, v := range r.Trimmed {
		if !check(v, true) || v.Logical.Length > math.MaxInt64-written {
			return false
		}
		written += v.Logical.Length
	}
	return written == s.TrimWritten && (pending == nil || check(*pending, false))
}
