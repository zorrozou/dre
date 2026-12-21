package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"reflect"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/job"
	"github.com/zorrozou/dre/internal/layout/graph"
)

// Hash each attachment in its own coordinates. The canonical plan already
// binds every descriptor, missing slot, role, size and stable member order.
func (checks *memberChecks) bindAttachments(ctx context.Context, st *job.State, v content.View, primary string, resume bool) (string, error) {
	members := graph.Companions(v)
	if len(members) == 0 {
		if len(st.Report.Attachments) != 0 {
			return "", c.ErrIdentity
		}
		return primary, nil
	}
	h := sha256.New()
	h.Write([]byte(primary))
	var records []c.AttachmentStatus
	gaps := 0
	for _, m := range members {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		d := m.Input.Descriptor()
		r := c.AttachmentStatus{Binding: m.Binding, Version: d.Version, Size: d.Read.Length, Missing: d.Kind == "missing"}
		if (st.Plan.Request.FastListing() || st.Plan.Request.InspectAllocation.Valid()) && !checks.wanted(m.ID) {
			r.MetadataOnly = true
			records = append(records, r)
			continue
		}
		id, err := checks.fingerprint(ctx, m.ID, m.Input, &r.Gaps, nil)
		if err != nil {
			return "", err
		}
		gaps += len(r.Gaps)
		if gaps > 65536 {
			return "", c.ErrBudget
		}
		h.Write([]byte(id))
		records = append(records, r)
	}
	if resume && !reflect.DeepEqual(records, st.Report.Attachments) {
		return "", c.ErrIdentity
	}
	st.Report.Attachments = records
	return hex.EncodeToString(h.Sum(nil)), nil
}
