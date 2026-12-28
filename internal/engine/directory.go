package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"strings"
	"unicode/utf8"

	"github.com/zorrozou/dre/internal/catalog"
	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
	"github.com/zorrozou/dre/internal/job"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/names"
)

func validDirectoryReport(r *c.DirectoryReport, w c.Span, options f.DirectoryOptions) bool {
	if r.Status != "completed" && r.Status != "partial" || r.Uninitialized < 0 || r.Scanned < 0 || r.Unreadable < 0 || r.Suppressed < 0 || r.Unmatched < 0 || len(r.Issues) > 96 || len(r.Pages)+len(r.Entries) > options.Limit {
		return false
	}
	if !r.Probe.Matched || r.Probe.Unsupported != "" {
		return r.Status == "partial" && len(r.Pages) == 0 && len(r.Entries) == 0
	}
	if r.Volume != r.Probe.VolumeID || r.BlockSize < 1 || r.BlockSize != r.Probe.BlockSize || r.Scanned > w.Length/r.BlockSize || r.Uninitialized > w.Length/r.BlockSize-r.Scanned || r.Unreadable > w.Length/r.BlockSize-r.Scanned-r.Uninitialized {
		return false
	}
	seen := make(map[int64]bool)
	for _, p := range r.Pages {
		if !w.Contains(p.Span) || p.Length != r.BlockSize || p.Offset%r.BlockSize != 0 || p.Owner == "" || p.Generation == "" || p.Kind == "" || seen[p.Offset] {
			return false
		}
		if p.State != "active" && p.State != "released" || p.Checksum != "passed" && p.Checksum != "unavailable" {
			return false
		}
		seen[p.Offset] = true
	}
	rows := make(map[int64]bool)
	for _, entry := range r.Entries {
		if entry.Kind != "file" && entry.Kind != "directory" || entry.Page < 0 || entry.Page >= len(r.Pages) || entry.Object == "" || entry.Evidence == "" || rows[entry.Offset] {
			return false
		}
		if entry.Target != "deleted" && !(options.IncludeLive && entry.Target == "allocated") {
			return false
		}
		if !r.Pages[entry.Page].Contains(c.Span{Offset: entry.Offset, Length: 1}) || len(entry.NameHex) > 510 || !utf8.ValidString(entry.Display) {
			return false
		}
		b, e := hex.DecodeString(entry.NameHex)
		if e != nil || strings.ToLower(entry.NameHex) != entry.NameHex {
			return false
		}
		path, ok := (names.Path{}).Child(string(b))
		if !ok || path.String() != entry.Display {
			return false
		}
		rows[entry.Offset] = true
	}
	return true
}

func inspectDirectories(ctx context.Context, reg driver.Registry, st *job.State, v content.View, resume bool, layoutID string) (string, error) {
	q := st.Plan.Request
	_, fs, e := reg.Resolve(q.Drivers)
	if e != nil {
		return "", e
	}
	if len(fs) != 1 || len(st.Plan.Filesystems) != 1 || fs[0].Spec != st.Plan.Filesystems[0] {
		return "", c.ErrIdentity
	}
	provider, ok := fs[0].Driver.(f.DirectoryInspector)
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
	options := f.DirectoryOptions{IncludeLive: q.IncludeLive, Limit: min(q.Budget.Candidates, 32768)}
	report := c.DirectoryReport{Driver: fs[0].Spec, Probe: probe, Status: "partial"}
	if probe.Matched && probe.Unsupported == "" {
		report, e = provider.InspectDirectories(ctx, vol, probe, options)
		if e != nil {
			return "", e
		}
	}
	member, ok := vol.Member("data")
	if !ok || report.Driver != fs[0].Spec || report.Probe != probe || !validDirectoryReport(&report, member.View.Descriptor().Read, options) {
		return "", c.ErrCorrupt
	}
	if resume && !reflect.DeepEqual(st.Report.Directories, &report) {
		return "", c.ErrIdentity
	}
	b, e := json.Marshal(report)
	if e != nil {
		return "", e
	}
	if len(b) > 10<<20 {
		return "", c.ErrBudget
	}
	h := sha256.New()
	h.Write([]byte(layoutID))
	h.Write(b)
	st.Report.Directories = &report
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (x *run) finishDirectories() error {
	st := x.state
	r := &st.Report
	if (r.Directories == nil) != layoutReportOnly(st) || r.MD != nil || r.LVM != nil || r.Allocation != nil || r.RawFragments != nil || len(r.Filesystems) > 0 || len(r.Volumes) > 0 || len(r.Candidates) > 0 || len(r.Receipts) > 0 || st.Pending != nil || st.Staging != nil || st.Cleanup != "" || st.Phase != "scan" && st.Phase != "done" {
		return c.ErrCorrupt
	}
	if e := x.ctx.Err(); e != nil {
		return e
	}
	if e := x.file.Check(); e != nil {
		return e
	}
	st.Phase = "done"
	r.Summary.Status = "completed"
	if r.Directories == nil || r.Directories.Status != "completed" || r.Layout != nil && r.Layout.Status != "consistent" {
		r.Summary.Status = "partial"
	}
	return x.save("done")
}
