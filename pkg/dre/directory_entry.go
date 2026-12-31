package dre

import (
	"context"
)

// DirectoryEntryDetail explains one observation in a checked offline
// diagnostic. DisplayPath is never an output path or a recovery grant.
// Ancestors follow the displayed path, nearest parent first. StopObject
// identifies a missing or repeated owner or the first one beyond a limit.
type DirectoryEntryDetail struct {
	JobID          string              `json:"job_id"`
	Snapshot       string              `json:"snapshot"`
	Status         string              `json:"status"`
	Driver         string              `json:"driver"`
	DriverVersion  string              `json:"driver_version"`
	Partition      int                 `json:"partition,omitempty"`
	DiagnosticOnly bool                `json:"diagnostic_only"`
	EntryRef       int                 `json:"entry_ref"`
	Entry          DirectoryEntry      `json:"entry"`
	Page           DirectoryWitness    `json:"page"`
	Observations   int                 `json:"observations"`
	DisplayPath    string              `json:"display_path"`
	Chain          string              `json:"chain"`
	Stop           string              `json:"stop"`
	StopObject     string              `json:"stop_object,omitempty"`
	Ancestors      []DirectoryAncestor `json:"ancestors,omitempty"`
}

// DirectoryWitness identifies the page selected by Entry.Page. Directory
// offsets are relative to the data member. The full routing tables remain
// in the checkpoint. The page generation belongs to the parent, never the
// named target. Journal sequence zero and leaf ordinal zero are valid.
type DirectoryWitness struct {
	Span
	Owner           string  `json:"owner"`
	Generation      string  `json:"generation"`
	State           string  `json:"state"`
	Kind            string  `json:"kind"`
	Checksum        string  `json:"checksum"`
	InodeRecord     *Span   `json:"inode_record,omitempty"`
	Ordinal         *int    `json:"ordinal,omitempty"`
	Sequence        *uint32 `json:"sequence,omitempty"`
	ReleaseSequence *uint32 `json:"release_sequence,omitempty"`
}

// DirectoryAncestor distinguishes a page naming its parent (ParentPage)
// from the record naming that directory (Name). Either can be absent.
// ParentPage is nil if the link is missing or contradictory.
type DirectoryAncestor struct {
	Object     string                `json:"object"`
	Parent     string                `json:"parent,omitempty"`
	ParentPage *int                  `json:"parent_page,omitempty"`
	PageCount  int                   `json:"page_count"`
	NameSource string                `json:"name_source"`
	Label      string                `json:"label"`
	Name       *DirectoryNameWitness `json:"name,omitempty"`
}

// DirectoryNameWitness uses the first of possibly many equal-name
// observations for one resolved identity. It makes no recency claim.
type DirectoryNameWitness struct {
	EntryRef     int    `json:"entry_ref"`
	Observations int    `json:"observations"`
	Page         int    `json:"page"`
	Offset       int64  `json:"offset"`
	NameHex      string `json:"name_hex"`
	Evidence     string `json:"evidence"`
	Target       string `json:"target"`
}

func (t *DirectoryEntryDetail) addOwner(d *DirectoryReport, n *directoryNode) {
	row := n.row
	a := DirectoryAncestor{Object: row.Object, Parent: row.Parent, PageCount: len(row.PageRefs), Label: n.label, NameSource: row.NameSource}
	if a.Parent != "" {
		for _, i := range row.PageRefs {
			if d.Pages[i].Parent == a.Parent {
				a.ParentPage = &i
				break
			}
		}
	}
	if a.NameSource == "observed" {
		i := row.EntryRefs[0]
		e := d.Entries[i]
		a.Name = &DirectoryNameWitness{EntryRef: i, Observations: len(row.EntryRefs), Page: e.Page, Offset: e.Offset, NameHex: e.NameHex, Evidence: e.Evidence, Target: e.Target}
	}
	t.Ancestors = append(t.Ancestors, a)
}

// QueryDirectoryEntry follows an entry_refs value returned by
// QueryDirectorySnapshot. Pin must be the same non-empty Snapshot.
func QueryDirectoryEntry(ctx context.Context, work, id, pin string, index int) (DirectoryEntryDetail, error) {
	return defaultEngine().QueryDirectoryEntry(ctx, work, id, pin, index)
}

// QueryDirectoryEntry accepts a registered inspector. All work is offline.
func (e *Engine) QueryDirectoryEntry(ctx context.Context, work, id, pin string, index int) (DirectoryEntryDetail, error) {
	if err := ctx.Err(); err != nil {
		return DirectoryEntryDetail{}, err
	}
	if pin == "" || index < 0 || index >= 32768 {
		return DirectoryEntryDetail{}, ErrRange
	}
	r, seal, err := e.readDirectorySnapshot(ctx, work, id, pin)
	if err != nil {
		return DirectoryEntryDetail{}, err
	}
	detail, err := explainDirectoryEntry(ctx, r, index)
	if err != nil {
		return DirectoryEntryDetail{}, err
	}
	detail.Snapshot = seal
	return detail, nil
}

func explainDirectoryEntry(ctx context.Context, r Report, index int) (DirectoryEntryDetail, error) {
	rows, err := explainDirectoryEntries(ctx, r, []int{index})
	if err != nil {
		return DirectoryEntryDetail{}, err
	}
	return rows[0], nil
}

func explainDirectoryEntries(ctx context.Context, r Report, refs []int) ([]DirectoryEntryDetail, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateEntryRefs(refs); err != nil {
		return nil, err
	}
	d := r.Directories
	if d == nil {
		return nil, ErrRange
	}
	rows := make([]DirectoryEntryDetail, len(refs))
	traces := make(map[int]*DirectoryEntryDetail, len(refs))
	for i, index := range refs {
		if index >= len(d.Entries) {
			return nil, ErrRange
		}
		t := &rows[i]
		*t = DirectoryEntryDetail{JobID: r.Summary.JobID, Status: r.Summary.Status, Driver: d.Driver.Name, DriverVersion: d.Driver.Version,
			DiagnosticOnly: true, EntryRef: index, Entry: d.Entries[index]}
		if r.Layout != nil && r.Layout.Selected != nil {
			t.Partition = r.Layout.Selected.Number
		}
		traces[index] = t
	}
	if _, err := browseDirectories(ctx, r, DirectoryTreeQuery{Summary: true}, traces, nil); err != nil {
		return nil, err
	}
	for i := range rows {
		t := &rows[i]
		if t.Observations == 0 || t.Stop == "" || len(t.Ancestors) == 0 {
			return nil, ErrCorrupt
		}
		p := d.Pages[t.Entry.Page]
		t.Page = DirectoryWitness{Span: p.Span, Owner: p.Owner, Generation: p.Generation, State: p.State, Kind: p.Kind, Checksum: p.Checksum, InodeRecord: p.InodeRecord}
		if p.Leaf != nil {
			t.Page.Ordinal = &p.Leaf.Ordinal
		}
		if p.Journal != nil {
			t.Page.Sequence = &p.Journal.Sequence
			t.Page.ReleaseSequence = &p.Journal.ReleaseSequence
		}

	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return rows, nil
}
