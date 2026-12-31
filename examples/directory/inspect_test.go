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

type fileHistoryExample struct{ withoutCommits }

func (e fileHistoryExample) InspectDirectoryFileHistory(ctx context.Context, v f.Volume, p f.Probe, opt f.DirectoryOptions, folders bool) (f.DirectoryReport, error) {
	if folders {
		return f.DirectoryReport{}, f.ErrRange
	}
	return e.InspectDirectoryHistory(ctx, v, p, opt)
}
func TestFileHistoryScope(t *testing.T) {
	src := filepath.Join(t.TempDir(), "image")
	if err := os.WriteFile(src, []byte("directory-sample"), 0400); err != nil {
		t.Fatal(err)
	}
	base := withoutCommits{&example{}}
	q := dre.Request{Source: src, Work: t.TempDir(), Output: t.TempDir(), Drivers: []string{"dirsample"}, InspectDirectories: true, DirectoryHistory: true, DirectoryFileHistory: true}
	limited, err := dre.New(base)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = limited.Plan(q); !errors.Is(err, dre.ErrGrant) {
		t.Fatal(err)
	}
	full, err := dre.New(fileHistoryExample{base})
	if err != nil {
		t.Fatal(err)
	}
	p, err := full.Plan(q)
	if err != nil {
		t.Fatal(err)
	}
	q.DirectoryFileHistory = false
	old, err := full.Plan(q)
	if err != nil || old.ID == p.ID {
		t.Fatal(err)
	}
	if _, err = full.Run(t.Context(), p, dre.Grant{PlanID: old.ID}); !errors.Is(err, dre.ErrGrant) {
		t.Fatal(err)
	}
	r, err := full.Run(t.Context(), p, dre.Grant{PlanID: p.ID})
	if err != nil || r.Directories == nil || r.Summary.Status != "partial" || len(r.Candidates) != 0 || len(r.Receipts) != 0 {
		t.Fatal(err, r)
	}
	if _, err = limited.QueryDirectorySnapshot(t.Context(), q.Work, p.ID, "", dre.DirectoryTreeQuery{}); !errors.Is(err, dre.ErrIdentity) {
		t.Fatal(err)
	}
}

// The selected method explicitly supplies slot diagnostics. The
// unselected driver has no directory inspector and no export scanner.
type records struct{}

// The second sector of this synthetic input holds a former entry,
// while the first sector contains the identifying owner record.
func (records) Spec() f.Spec { return f.Spec{Name: "recordsample", Version: "1"} }
func (records) Probe(context.Context, f.Volume) (f.Probe, error) {
	return f.Probe{Matched: true, VolumeID: "records", BlockSize: 512, Reason: "two synthetic sectors"}, nil
}
func (records) Open(context.Context, f.Volume, f.Probe) (f.Scanner, error) {
	panic("unexpected export")
}
func (records) Methods() []string { return []string{"slots"} }
func (r records) SelectMethods(methods []string) (f.Driver, error) {
	if len(methods) != 1 || methods[0] != "slots" {
		return nil, f.ErrRange
	}
	return selectedRecords{r}, nil
}

type selectedRecords struct{ records }
type slotReader struct{ records }

var _ f.DirectoryInspectionMethod = selectedRecords{}

func (r selectedRecords) DirectoryInspector() f.DirectoryInspector { return slotReader{r.records} }

func (r slotReader) InspectDirectories(ctx context.Context, v f.Volume, p f.Probe, opt f.DirectoryOptions) (f.DirectoryReport, error) {
	var none f.DirectoryReport
	m, e := v.Single()
	if e != nil || m.Size != 1024 {
		return none, f.ErrRange
	}
	if opt.Limit < 2 {
		return none, f.ErrBudget
	}
	hdr, ok, e := f.Exact(ctx, m.View, 0, 16)
	if e != nil {
		return none, e
	}
	if !ok || string(hdr) != "record number 01" {
		return none, f.ErrCorrupt
	}
	entry, ok, e := f.Exact(ctx, m.View, 560, 24)
	if e != nil {
		return none, e
	}
	if !ok || string(entry[:8]) != "free0024" || string(entry[8:16]) != "old-name" || string(entry[20:24]) != "0560" {
		return none, f.ErrCorrupt
	}
	pos := int64(560)
	record := f.Span{Length: 256}
	free := f.Span{Offset: pos, Length: 24}
	slot := f.DirectorySlot{Length: 24, Unused: &free, TagOffset: &pos, ObjectBytes: 4, NameHash: hex.EncodeToString(entry[16:20])}
	return f.DirectoryReport{
		Driver: r.Spec(), Probe: p, Volume: p.VolumeID, BlockSize: p.BlockSize, Status: "partial",
		Pages:   []f.DirectoryPage{{InodeRecord: &record, Span: f.Span{Offset: 512, Length: 512}, Owner: "1", Parent: "1", Generation: "3", Kind: "block", State: "active", Checksum: "unavailable"}},
		Entries: []f.DirectoryEntry{{Page: 0, Offset: pos, Slot: &slot, Object: "24", Kind: "unknown", Evidence: "slack", NameHex: hex.EncodeToString(entry[8:16]), Display: "old-name", Target: "deleted"}},
	}, nil
}

func TestExplicitSlots(t *testing.T) {
	source := filepath.Join(t.TempDir(), "two-sectors")
	image := make([]byte, 1024)
	copy(image, "record number 01")
	copy(image[560:], "free0024old-namesum40560")
	if err := os.WriteFile(source, image, 0400); err != nil {
		t.Fatal(err)
	}
	e, err := dre.New(records{})
	if err != nil {
		t.Fatal(err)
	}
	q := dre.Request{Source: source, Work: t.TempDir(), Output: t.TempDir(), Drivers: []string{"recordsample"}, InspectDirectories: true}
	if _, err := e.Plan(q); err == nil {
		t.Fatal("implicit slots")
	}
	q.Methods = []string{"slots"}
	p, err := e.Plan(q)
	if err != nil {
		t.Fatal(err)
	}
	ref := dre.Grant{PlanID: p.ID}
	r, err := e.Run(t.Context(), p, ref)
	if err != nil || len(r.Receipts) != 0 || len(r.Candidates) != 0 || r.Summary.Written != 0 {
		t.Fatal(err)
	}
	a, err := dre.BrowseDirectories(t.Context(), r, dre.DirectoryTreeQuery{Filter: &dre.DirectoryHintFilter{Kind: "unknown", Evidence: "slack"}})
	if err != nil || a.UnknownNames != 1 || a.FileNames != 0 || len(a.Entries) != 1 || a.Entries[0].DisplayPath != "old-name" {
		t.Fatal(a, err)
	}
	again, err := e.Resume(t.Context(), p, ref)
	if err != nil || !reflect.DeepEqual(again.Directories, r.Directories) {
		t.Fatal(err)
	}
	if out, err := os.ReadDir(q.Output); err != nil || len(out) != 0 {
		t.Fatal(out, err)
	}
}

type parentReader struct {
	*example
	mode string
}

func (p parentReader) InspectDirectoryParents(ctx context.Context, v f.Volume, probe f.Probe, opt f.DirectoryOptions, history bool) (f.DirectoryReport, error) {
	if history || opt.IncludeLive {
		return f.DirectoryReport{}, f.ErrRange
	}
	r, err := p.InspectDirectories(ctx, v, probe, opt)
	if err != nil {
		return r, err
	}
	x := &r.Entries[0]
	x.Evidence = "row"
	x.Kind = "directory"
	x.Target = "allocated"
	switch p.mode {
	case "file":
		x.Kind = "file"
	case "slack":
		x.Evidence = "slack"
	case "released":
		r.Pages[0].State = "released"
	case "outside":
		x.Page = 1
	}
	return r, nil
}

func TestDirectoryParentsGrant(t *testing.T) {
	src := filepath.Join(t.TempDir(), "disk")
	if e := os.WriteFile(src, []byte("directory-sample"), 0400); e != nil {
		t.Fatal(e)
	}
	q := dre.Request{Source: src, Work: t.TempDir(), Output: t.TempDir(), Drivers: []string{"dirsample"}, InspectDirectories: true, IncludeLiveDirectories: true}
	plain, err := dre.New(&example{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = plain.Plan(q); !errors.Is(err, dre.ErrGrant) {
		t.Fatal(err)
	}
	for _, mode := range []string{"file", "slack", "released", "outside", "valid"} {
		q.Work = t.TempDir()
		e, err := dre.New(parentReader{&example{}, mode})
		if err != nil {
			t.Fatal(err)
		}
		plan, err := e.Plan(q)
		if err != nil {
			t.Fatal(err)
		}
		if !plan.Request.IncludeLiveDirectories || plan.Request.IncludeLive {
			t.Fatal(plan)
		}
		grant := dre.Grant{PlanID: plan.ID}
		result, err := e.Run(t.Context(), plan, grant)
		if mode != "valid" {
			if !errors.Is(err, dre.ErrCorrupt) || result.Directories != nil {
				t.Fatal(mode, result, err)
			}
			continue
		}
		if err != nil || result.Directories == nil || len(result.Directories.Entries) != 1 || len(result.Receipts) != 0 {
			t.Fatal(result, err)
		}
		snap, err := e.QueryDirectorySnapshot(t.Context(), q.Work, plan.ID, "", dre.DirectoryTreeQuery{})
		if err != nil || snap.FileNames != 0 || snap.Directories != 2 || snap.Snapshot == "" {
			t.Fatal(snap, err)
		}
		row, err := e.QueryDirectoryEntry(t.Context(), q.Work, plan.ID, snap.Snapshot, 0)
		if err != nil || row.Entry.Kind != "directory" || row.Entry.Target != "allocated" {
			t.Fatal(row, err)
		}
		if _, err = e.Resume(t.Context(), plan, grant); err != nil {
			t.Fatal(err)
		}
	}
	if files, err := os.ReadDir(q.Output); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
}
