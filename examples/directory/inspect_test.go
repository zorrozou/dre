// An independent metadata-only driver. It has no path to an output file.
package directory_test

import (
	"context"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/zorrozou/dre/pkg/dre"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type example struct{ offset int64 }

func (*example) Spec() f.Spec { return f.Spec{Name: "dirsample", Version: "1"} }
func (*example) Probe(context.Context, f.Volume) (f.Probe, error) {
	return f.Probe{Matched: true, VolumeID: "sample", BlockSize: 16, Reason: "fixed test layout"}, nil
}
func (*example) Open(context.Context, f.Volume, f.Probe) (f.Scanner, error) {
	panic("a metadata query should not open an export scanner")
}
func (e *example) InspectDirectories(ctx context.Context, v f.Volume, p f.Probe, options f.DirectoryOptions) (f.DirectoryReport, error) {
	var r f.DirectoryReport
	if options.Limit < 2 {
		return r, f.ErrBudget
	}
	m, ok := v.Member("data")
	if !ok {
		return r, f.ErrRange
	}
	b, present, err := f.Exact(ctx, m.View, 0, 16)
	if err != nil {
		return r, err
	}
	if !present {
		return r, f.ErrGap
	}
	r = f.DirectoryReport{Driver: e.Spec(), Probe: p, Volume: p.VolumeID, Status: "completed", BlockSize: 16, Scanned: 1,
		Pages:   []f.DirectoryPage{{Span: f.Span{Length: 16}, Owner: "2", Generation: "1", Parent: "2", Kind: "root", State: "active", Checksum: "unavailable"}},
		Entries: []f.DirectoryEntry{{Page: 0, Offset: e.offset, Object: "19", Kind: "file", Evidence: "slack", NameHex: hex.EncodeToString(b), Display: string(b), Target: "deleted"}},
	}
	return r, nil
}

func TestObserve(t *testing.T) {
	provider := &example{}
	eng, e := dre.New(provider)
	if e != nil {
		t.Fatal(e)
	}
	src := filepath.Join(t.TempDir(), "sample")
	if e = os.WriteFile(src, []byte("directory-sample"), 0400); e != nil {
		t.Fatal(e)
	}
	q := dre.Request{Source: src, Work: t.TempDir(), Output: t.TempDir(), Drivers: []string{"dirsample"}, InspectDirectories: true}
	plan, e := eng.Plan(q)
	if e != nil {
		t.Fatal(e)
	}
	grant := dre.Grant{PlanID: plan.ID}
	report, e := eng.Run(t.Context(), plan, grant)
	if e != nil || report.Directories == nil || len(report.Candidates) != 0 || len(report.Receipts) != 0 || report.Summary.Written != 0 {
		t.Fatal(report, e)
	}
	page, e := dre.QueryDirectoryTree(t.Context(), q.Work, plan.ID, dre.DirectoryTreeQuery{})
	if e != nil || page.Rows != 2 || page.FileNames != 1 || page.Entries[1].DisplayPath != "directory-sample" {
		t.Fatal(page, e)
	}
	repeated, e := eng.Resume(t.Context(), plan, grant)
	if e != nil || !reflect.DeepEqual(repeated.Directories, report.Directories) {
		t.Fatal(e)
	}
	provider.offset = 1 // Another valid entry location is still a changed observation.
	if _, e := eng.Resume(t.Context(), plan, grant); !errors.Is(e, dre.ErrIdentity) {
		t.Fatal(e)
	}
	provider.offset = 16
	if _, e := eng.Resume(t.Context(), plan, grant); !errors.Is(e, dre.ErrCorrupt) {
		t.Fatal(e)
	}
	files, e := os.ReadDir(q.Output)
	if e != nil || len(files) > 0 {
		t.Fatal(e, files)
	}
}

// A driver can opt in separately, using the same public registration.
// This fixture has no historical transaction, so it must not infer one.
type withoutCommits struct{ *example }

func (d withoutCommits) InspectDirectoryHistory(ctx context.Context, v f.Volume, p f.Probe, options f.DirectoryOptions) (f.DirectoryReport, error) {
	r, e := d.InspectDirectories(ctx, v, p, options)
	if e != nil {
		return r, e
	}
	r.Status = "partial"
	r.Issues = []f.Finding{{Check: "journal", Result: "incomplete", Reason: "no paired commits"}}
	return r, nil
}

func TestHistoryRequiresSeparateOption(t *testing.T) {
	src := filepath.Join(t.TempDir(), "image")
	if e := os.WriteFile(src, []byte("directory-sample"), 0400); e != nil {
		t.Fatal(e)
	}
	original := &example{}
	q := dre.Request{Source: src, Work: t.TempDir(), Output: t.TempDir(), Drivers: []string{"dirsample"}, InspectDirectories: true, DirectoryHistory: true}
	bare, e := dre.New(original)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = bare.Plan(q); !errors.Is(e, dre.ErrGrant) {
		t.Fatal(e)
	}
	extended, e := dre.New(withoutCommits{original})
	if e != nil {
		t.Fatal(e)
	}
	detailed, e := extended.Plan(q)
	if e != nil {
		t.Fatal(e)
	}
	q.DirectoryHistory = false
	ordinary, e := extended.Plan(q)
	if e != nil || ordinary.ID == detailed.ID {
		t.Fatal(ordinary.ID, detailed.ID, e)
	}
	if _, e = extended.Run(t.Context(), detailed, dre.Grant{PlanID: ordinary.ID}); !errors.Is(e, dre.ErrGrant) {
		t.Fatal(e)
	}
	r, e := extended.Run(t.Context(), detailed, dre.Grant{PlanID: detailed.ID})
	if e != nil || r.Directories == nil || r.Summary.Status != "partial" || len(r.Directories.Issues) != 1 || len(r.Receipts) != 0 || len(r.Candidates) != 0 {
		t.Fatal(r, e)
	}
}
