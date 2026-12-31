package dre

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"math"
	"slices"
	"strings"

	"github.com/zorrozou/dre/internal/catalog"
)

// FolderQuery navigates whole deliveries under an exact relative directory.
// Empty Directory selects the root. BySize sorts immediate child directories
// by descending whole bytes, then name. Token pins the view across pages.
type FolderQuery struct {
	Jobs      []VersionRef `json:"jobs"`
	Directory string       `json:"directory,omitempty"`
	BySize    bool         `json:"by_size,omitempty"`
	Token     string       `json:"token,omitempty"`
	Summary   bool         `json:"summary,omitempty"`
	Offset    int          `json:"offset,omitempty"`
	Limit     int          `json:"limit,omitempty"`
}

// FolderTotals counts a whole receipt once per scope, even for hard links.
// Labels counts all distinct confirmed (path, stream) pairs per receipt.
// NamedStreams counts whole receipts with a nonempty stream identity.
type FolderTotals struct {
	Jobs            int   `json:"jobs"`
	Whole           int   `json:"whole"`
	WholeBytes      int64 `json:"whole_bytes"`
	Labels          int64 `json:"confirmed_labels"`
	NamedStreams    int   `json:"named_streams"`
	OriginalMatches int   `json:"original_matches"`
	SharedMapping   int   `json:"ntfs_shared_mapping_whole"`
}

// FolderEntry covers the whole child subtree. FirstSource and FirstReceipt
// are zero-based addresses into Sources and the ordinary receipts in that
// job. They are examples, not rankings or claims of exclusive ownership.
type FolderEntry struct {
	Directory string `json:"directory"`
	FolderTotals
	FirstSource  int `json:"first_source"`
	FirstReceipt int `json:"first_receipt"`
}

// FolderPage separates job totals (all input) from the selected subtree and
// its direct files. Direct and different child scopes may share receipts.
// CheckedNow is always false. Use Verify for the current exported bytes.
type FolderPage struct {
	Sources    []InventorySource `json:"sources"`
	Totals     InventoryTotals   `json:"totals"`
	CheckedNow bool              `json:"checked_now"`
	Directory  string            `json:"directory"`
	BySize     bool              `json:"by_size,omitempty"`
	Token      string            `json:"token"`
	Subtree    FolderTotals      `json:"subtree"`
	Direct     FolderTotals      `json:"direct"`
	Rows       int               `json:"rows"`
	Offset     int               `json:"offset"`
	Next       int               `json:"next,omitempty"`
	Items      []FolderEntry     `json:"items,omitempty"`
}

// QueryFolders reads only finished delivery checkpoints. A failed or
// cancelled read of any job discards the complete response.
func QueryFolders(ctx context.Context, work string, q FolderQuery) (FolderPage, error) {
	var zero FolderPage
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	base := InventoryQuery{Jobs: q.Jobs, Token: q.Token, Summary: q.Summary, Offset: q.Offset, Limit: q.Limit}
	if work == "" || !base.valid() || q.Directory != "" && !catalog.SafePath(q.Directory) {
		return zero, ErrRange
	}
	if q.Limit == 0 {
		q.Limit = 64
	}
	idx := newFolderIndex(q.Directory)
	var p InventoryPage
	for _, ref := range q.Jobs {
		if err := p.readInventory(ctx, work, ref, idx); err != nil {
			return zero, err
		}
	}
	if q.Directory == "" && (idx.subtree.Whole != p.Totals.Whole-p.Totals.Unplaced || idx.subtree.Labels != p.Totals.Labels) {
		return zero, ErrCorrupt
	}
	token := folderToken(p.token(), q)
	if q.Token != "" && q.Token != token {
		return zero, ErrIdentity
	}
	result := FolderPage{Sources: p.Sources, Totals: p.Totals, Directory: q.Directory, BySize: q.BySize, Token: token,
		Subtree: idx.subtree.FolderTotals, Direct: idx.direct.FolderTotals, Offset: q.Offset, Rows: len(idx.groups)}
	if !q.Summary && q.Offset < result.Rows {
		if err := idx.page(ctx, q, &result); err != nil {
			return zero, err
		}
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	return result, nil
}

func folderToken(snapshot string, q FolderQuery) string {
	order := "name"
	if q.BySize {
		order = "bytes"
	}
	sum := sha256.Sum256([]byte("dre/folders/1\n" + snapshot + "\n" + order + "\n" + q.Directory))
	return hex.EncodeToString(sum[:])
}

// Labels arrive grouped first by source, then by receipt. This keeps the
// working set proportional to the immediate children, even for deep trees.
// Keys contain just the component, never a reference into a previous job.
type folderIndex struct {
	prefix          string
	groups          map[string]*folderBucket
	subtree, direct folderBucket
	current         folderReceipt
	labelBytes      int
}

type folderReceipt struct {
	source, receipt  int
	size             int64
	original, shared bool
}

type folderBucket struct {
	FolderEntry
	lastSource, lastReceipt int
}

func newFolderIndex(directory string) *folderIndex {
	if directory != "" {
		directory += "/"
	}
	return &folderIndex{prefix: directory, groups: make(map[string]*folderBucket), current: folderReceipt{source: -1}}
}

func (a *folderIndex) whole(source, receipt int, r *Receipt, _ string, original, shared bool) error {
	a.current = folderReceipt{source: source, receipt: receipt, size: r.Logical.Length, original: original, shared: shared}
	return nil
}

func (a *folderIndex) label(path, stream string) error {
	if a.current.source < 0 {
		return ErrCorrupt
	}
	relative, ok := strings.CutPrefix(path, a.prefix)
	if !ok {
		return nil
	}
	if err := a.subtree.record(a.current, stream != ""); err != nil {
		return err
	}
	name, _, child := strings.Cut(relative, "/")
	if !child {
		return a.direct.record(a.current, stream != "")
	}
	b := a.groups[name]
	if b == nil {
		if len(a.groups) >= MaxInventoryGroups || len(name) > MaxInventoryLabelBytes-a.labelBytes {
			return ErrBudget
		}
		a.labelBytes += len(name)
		b = &folderBucket{}
		a.groups[strings.Clone(name)] = b
	}
	return b.record(a.current, stream != "")
}

func (b *folderBucket) record(r folderReceipt, named bool) error {
	if b.Labels == math.MaxInt64 {
		return ErrBudget
	}
	b.Labels++
	if b.Whole == 0 {
		b.FirstSource, b.FirstReceipt = r.source, r.receipt
	} else if b.lastSource == r.source && b.lastReceipt == r.receipt {
		return nil
	}
	if r.size < 0 || r.size > math.MaxInt64-b.WholeBytes {
		return ErrBudget
	}
	if b.Whole == 0 || b.lastSource != r.source {
		b.Jobs++
	}
	b.lastSource, b.lastReceipt = r.source, r.receipt
	b.Whole++
	b.WholeBytes += r.size
	if named {
		b.NamedStreams++
	}
	if r.original {
		b.OriginalMatches++
	}
	if r.shared {
		b.SharedMapping++
	}
	return nil
}

func (a *folderIndex) page(ctx context.Context, q FolderQuery, p *FolderPage) error {
	type child struct {
		name  string
		group *folderBucket
	}
	rows := make([]child, 0, len(a.groups))
	for k, g := range a.groups {
		if err := ctx.Err(); err != nil {
			return err
		}
		rows = append(rows, child{k, g})
	}
	slices.SortFunc(rows, func(x, y child) int {
		if q.BySize && x.group.WholeBytes != y.group.WholeBytes {
			return cmp.Compare(y.group.WholeBytes, x.group.WholeBytes)
		}
		return strings.Compare(x.name, y.name)
	})
	// QueryFolders checked Offset against the row count before adding Limit.
	end := min(q.Offset+q.Limit, len(rows))
	for _, v := range rows[q.Offset:end] {
		if err := ctx.Err(); err != nil {
			return err
		}
		entry := v.group.FolderEntry
		entry.Directory = a.prefix + v.name
		p.Items = append(p.Items, entry)
	}
	if end < len(rows) {
		p.Next = end
	}
	return nil
}
