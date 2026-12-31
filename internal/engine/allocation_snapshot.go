package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/job"
	"github.com/zorrozou/dre/internal/policy"
	"github.com/zorrozou/dre/pkg/usage"
)

// AllocationSnapshot accepts completed current-space inspections only.
// Never materialize a graph, open a source, recover a file or resume a job.
func AllocationSnapshot(ctx context.Context, st *job.State, id string) (c.AllocationProfile, error) {
	var empty c.AllocationProfile
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if st == nil || !policy.BoundPlan(st.Plan, c.Grant{PlanID: id}) {
		return empty, c.ErrIdentity
	}
	p, r := st.Plan, &st.Report
	q, s, a := p.Request, r.Summary, r.Allocation
	if st.Phase != "done" || a == nil || q.PriorFile != nil || q.AllocationHistory || !q.InspectAllocation.Valid() {
		return empty, c.ErrRange
	}
	if st.Pending != nil || st.Staging != nil || st.Cleanup != "" || st.Batch != nil || len(r.Candidates) != 0 || len(r.Receipts) != 0 || len(r.Trimmed) != 0 || r.RawFragments != nil ||
		r.MD != nil || r.LVM != nil || r.Directories != nil || r.Inodes != nil || len(r.Filesystems) != 0 || len(r.Volumes) != 0 ||
		s.JobID != id || s.Written != 0 || s.Delivered != 0 || s.Scanned != 0 || s.Candidates != 0 || s.Withheld != 0 || s.ReadBytes < 0 || q.Budget.ReadBytes < 0 || q.Budget.ReadBytes != 0 && s.ReadBytes > q.Budget.ReadBytes {
		return empty, c.ErrCorrupt
	}
	tokens := strings.Split(p.Algorithm, "+")
	if !slices.Contains(tokens, "allocation/1") || slices.Contains(tokens, "allocation-bins/1") != (q.AllocationBins > 0) ||
		slices.Contains(tokens, "allocation-history/1") || len(p.Filesystems) != 1 || p.Filesystems[0] != a.Driver ||
		len(q.Drivers) != 1 || q.Drivers[0] != a.Driver.Name || len(q.Methods) > 1 ||
		a.Span != q.InspectAllocation || a.Member != q.AllocationMember || a.History || a.Prior != nil {
		return empty, c.ErrCorrupt
	}
	status := "completed"
	if a.Status != "completed" || r.Layout != nil && r.Layout.Status != "consistent" {
		status = "partial"
	}
	if s.Status != status {
		return empty, c.ErrCorrupt
	}
	base, e := savedInspectionBase(p, r, a)
	if e != nil {
		return empty, e
	}
	sum, e := allocationDigest(base, *a)
	if e != nil || sum != st.Digest {
		return empty, c.ErrCorrupt
	}
	return usage.SavedProfile(ctx, *a, q.AllocationBins, min(q.Budget.Candidates, 8192))
}

// Replay the digest inputs from resolveView and bindAttachments. An
// explicitly verified member had no missing bytes. Its second hash input
// is therefore the hash of an empty gap list. This checks a saved claim,
// not the present state of the original volume.
// With a nil allocation, verify a directory inspection's primary
// view only. Its member-relative addresses are checked by the caller.
func savedInspectionBase(p c.PlanSpec, r *c.Report, a *c.AllocationReport) (string, error) {
	q := p.Request
	if !p.View.Read.Valid() || p.View.Read != q.Read || (q.Partition != 0) != (r.Layout != nil) {
		return "", c.ErrCorrupt
	}
	data := p.View
	if l := r.Layout; l != nil {
		part := l.Selected
		if part == nil || part.Number != q.Partition || part.Available == nil || !part.Declared.Contains(*part.Available) || part.Available.Offset != part.Declared.Offset || !data.Read.Contains(*part.Available) {
			return "", c.ErrCorrupt
		}
		data.Read = *part.Available
	}
	var ports []c.Binding
	if q.Storage != nil {
		ports = q.Storage.Attachments
	}
	if len(q.MemberSHA256) != len(r.VerifiedMembers) || len(q.MemberSHA256) == 0 && len(r.Attachments) != 0 ||
		len(q.MemberSHA256) != 0 && len(r.Attachments) != len(ports) {
		return "", c.ErrCorrupt
	}
	checks := newMemberChecks(q)
	matched := a == nil
	member := func(id string, d c.ViewDescriptor) (string, error) {
		if a != nil && id == a.Member {
			if matched || d.Kind == "missing" || d.Version != a.Version || !(c.Span{Length: d.Read.Length}).Contains(a.Span) {
				return "", c.ErrCorrupt
			}
			matched = true
		}
		if !checks.wanted(id) {
			return "", nil
		}
		i := len(checks.verified)
		if i >= len(r.VerifiedMembers) || d.Kind == "missing" {
			return "", c.ErrCorrupt
		}
		v := r.VerifiedMembers[i]
		if !job.ValidID(v.SHA256) || checks.record(id, d.Read.Length, false, v.SHA256) != nil {
			return "", c.ErrCorrupt
		}
		raw, _ := hex.DecodeString(v.SHA256)
		gaps := sha256.Sum256(nil)
		sum := sha256.Sum256(append(raw, gaps[:]...))
		return hex.EncodeToString(sum[:]), nil
	}
	base, e := member("data", data)
	if e != nil {
		return "", e
	}
	if r.Layout != nil {
		b, err := json.Marshal(r.Layout)
		if err != nil {
			return "", err
		}
		sum := sha256.Sum256(append(b, base...))
		base = hex.EncodeToString(sum[:])
	}
	h := sha256.New()
	h.Write([]byte(base))
	for i, port := range ports {
		var d c.ViewDescriptor
		for _, v := range p.Views {
			if v.ID == port.View {
				d = v
				break
			}
		}
		if d.ID == "" || !d.Read.Valid() {
			return "", c.ErrCorrupt
		}
		if len(r.Attachments) != 0 {
			v := r.Attachments[i]
			if v.Binding != port || v.MetadataOnly == checks.wanted(port.ID) || v.Version != d.Version || v.Size != d.Read.Length || v.Missing != (d.Kind == "missing") || len(v.Gaps) != 0 {
				return "", c.ErrCorrupt
			}
		}
		fingerprint, err := member(port.ID, d)
		if err != nil {
			return "", err
		}
		h.Write([]byte(fingerprint))
	}
	saved := *r
	if !matched || checks.finish(&saved, true) != nil {
		return "", c.ErrCorrupt
	}
	if len(r.Attachments) != 0 {
		base = hex.EncodeToString(h.Sum(nil))
	}
	return base, nil
}
