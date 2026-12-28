package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/zorrozou/dre/internal/catalog"
	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
	"github.com/zorrozou/dre/internal/job"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"reflect"
	"slices"
)

func inspectInodes(ctx context.Context, reg driver.Registry, st *job.State, v content.View, resume bool, layoutID string) (string, error) {
	q := st.Plan.Request
	_, fs, e := reg.Resolve(q.Drivers)
	if e != nil {
		return "", e
	}
	if len(fs) != 1 || len(st.Plan.Filesystems) != 1 || fs[0].Spec != st.Plan.Filesystems[0] {
		return "", c.ErrIdentity
	}
	provider, ok := fs[0].Driver.(f.InodeInspector)
	if !ok {
		return "", c.ErrIdentity
	}
	vol, e := catalog.Volume(v)
	if e != nil {
		return "", e
	}
	probe, e := fs[0].Driver.Probe(ctx, vol)
	if e != nil {
		return "", e
	}
	report := c.InodeReport{Driver: fs[0].Spec, Probe: probe, Status: "partial"}
	if probe.Matched && probe.Unsupported == "" {
		report, e = provider.InspectInodes(ctx, vol, probe, f.InodeOptions{Map: q.InodeMap, Details: q.InodeDetails, Numbers: slices.Clone(q.InspectInodes), IncludeLive: q.IncludeLive})
		if e != nil {
			return "", e
		}
	}
	member, ok := vol.Member("data")
	if !ok || report.Driver != fs[0].Spec || report.Probe != probe || !job.ValidInodeReport(&report, member.View.Descriptor().Read, q) {
		return "", c.ErrCorrupt
	}
	if resume && !reflect.DeepEqual(st.Report.Inodes, &report) {
		return "", c.ErrIdentity
	}
	b, e := json.Marshal(report)
	if e != nil {
		return "", e
	}
	if len(b) > 1<<20 {
		return "", c.ErrBudget
	}
	h := sha256.New()
	h.Write([]byte(layoutID))
	h.Write(b)
	st.Report.Inodes = &report
	return hex.EncodeToString(h.Sum(nil)), nil
}
