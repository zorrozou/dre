package dre

import (
	"encoding/hex"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/zorrozou/dre/pkg/names"
)

// DirectoryHintFilter selects whole rows of an already resolved diagnostic
// view. All nonempty fields must match. State describes the displayed row,
// whereas Evidence and the raw name select a supporting entry of that row.
// These options cannot confer authority to read or export file contents.
type DirectoryHintFilter struct {
	// GapOf selects the same gap as an observation in a pinned
	// snapshot. A fully named path has no gap and matches no rows.
	// The zero reference is valid. Do not combine with the triple.
	GapOf *int `json:"gap_of,omitempty"`
	// Copy all three fields from one DirectoryGap. GapTarget is the
	// observed name's target, which may differ from a page owner's State.
	GapTarget string `json:"gap_target,omitempty"`
	GapReason string `json:"gap_reason,omitempty"`
	GapObject string `json:"gap_object,omitempty"`
	// Literal, case-sensitive fragments of original components. Only
	// observed ancestors in the displayed chain count as folders.
	NameContains   string `json:"name_contains,omitempty"`
	FolderContains string `json:"folder_contains,omitempty"`
	// Under matches a strict ancestor by directory page identity. It
	// never matches a generated label, an absent owner or a cycle.
	Under string `json:"under,omitempty"`
	// Chain classifies the displayed path to the root. This is separate
	// from NameSource, which describes only the final component.
	Chain      string `json:"chain,omitempty"`
	Name       string `json:"name,omitempty"`
	NameHex    string `json:"name_hex,omitempty"`
	Object     string `json:"object,omitempty"`
	Parent     string `json:"parent,omitempty"`
	Kind       string `json:"kind,omitempty"`
	State      string `json:"state,omitempty"`
	NameSource string `json:"name_source,omitempty"`
	Evidence   string `json:"evidence,omitempty"`
}

func (f *DirectoryHintFilter) hasGap() bool {
	return f != nil && (f.GapOf != nil || f.GapTarget != "" || f.GapReason != "" || f.GapObject != "")
}

func (f DirectoryHintFilter) validGap() bool {
	if !f.hasGap() {
		return true
	}
	if f.GapOf != nil {
		return *f.GapOf >= 0 && *f.GapOf < 32768 && f.GapTarget == "" && f.GapReason == "" && f.GapObject == ""
	}
	switch f.GapTarget {
	case "deleted", "allocated", "untracked":
	default:
		return false
	}
	switch f.GapReason {
	case "missing-name", "conflict", "cycle", "depth", "length", "missing-owner", "missing-parent":
	default:
		return false
	}
	return f.GapObject != "" && directoryIdentifier(f.GapObject)
}

func validHintPart(s string) bool {
	return len(s) <= 255 && utf8.ValidString(s) && !strings.ContainsAny(s, "/\\:") && strings.IndexFunc(s, unicode.IsControl) < 0
}

// Directory entries have already been checked against their raw bytes.
// Search bytes, not hexadecimal characters or the escaped display label.
func hintContains(rawHex, part string) bool {
	b, err := hex.DecodeString(rawHex)
	return err == nil && strings.Contains(string(b), part)
}

// Return a private copy with one canonical byte representation. Display
// substitutions, case folding and Unicode normalization are never lookup keys.
func normalizeDirectoryFilter(q *DirectoryHintFilter) (DirectoryHintFilter, error) {
	var zero DirectoryHintFilter
	if q == nil {
		return zero, nil
	}
	f := *q
	if f == zero || !f.validGap() || !validHintPart(f.NameContains) || !validHintPart(f.FolderContains) ||
		f.NameContains != "" && (f.Name != "" || f.NameHex != "") || f.Under != "" && !directoryIdentifier(f.Under) ||
		f.Chain != "" && f.Chain != "rooted" && f.Chain != "gapped" && f.Chain != "detached" ||
		f.Object != "" && !directoryIdentifier(f.Object) || f.Parent != "" && !directoryIdentifier(f.Parent) ||
		f.Kind != "" && f.Kind != "file" && f.Kind != "directory" && f.Kind != "unknown" ||
		f.State != "" && f.State != "active" && f.State != "released" && f.State != "allocated" && f.State != "deleted" && f.State != "untracked" ||
		f.NameSource != "" && f.NameSource != "root" && f.NameSource != "generated" && f.NameSource != "observed" && f.NameSource != "conflict" ||
		f.Evidence != "" && f.Evidence != "row" && f.Evidence != "slack" && f.Evidence != "journal" {
		return zero, ErrRange
	}
	raw := f.Name
	if !utf8.ValidString(raw) || len(raw) > 255 || len(f.NameHex) > 510 {
		return zero, ErrRange
	}
	if f.NameHex != "" {
		bytes, err := hex.DecodeString(f.NameHex)
		if err != nil || raw != "" {
			return zero, ErrRange
		}
		raw = string(bytes)
	}
	if raw != "" {
		if _, ok := (names.Path{}).Child(raw); !ok || raw == "." || raw == ".." {
			return zero, ErrRange
		}
		f.NameHex = hex.EncodeToString([]byte(raw))
		f.Name = ""
	}
	return f, nil
}

// directoryChain is computed while following page owners, before
// filtering or sorting. Never parse a display string for membership.
type directoryChain struct {
	folder    bool
	under     bool
	cycle     bool
	generated bool
}

func (c directoryChain) kind(detached bool) string {
	if detached {
		return "detached"
	}
	if c.generated {
		return "gapped"
	}
	return "rooted"
}

func (f DirectoryHintFilter) matches(row DirectoryTreeRow, d *DirectoryReport, chain directoryChain) bool {
	if f.FolderContains != "" && (!chain.folder || chain.cycle) || f.Under != "" && (!chain.under || chain.cycle) || f.Chain != "" && f.Chain != chain.kind(row.Detached) {
		return false
	}
	if f.Object != "" && f.Object != row.Object || f.Parent != "" && f.Parent != row.Parent ||
		f.Kind != "" && f.Kind != row.Kind || f.State != "" && f.State != row.State ||
		f.NameSource != "" && f.NameSource != row.NameSource {
		return false
	}
	if f.NameContains == "" && f.NameHex == "" && f.Evidence == "" {
		return true
	}
	for _, i := range row.EntryRefs {
		x := d.Entries[i]
		if f.NameContains != "" && !hintContains(x.NameHex, f.NameContains) || f.NameHex != "" && x.NameHex != f.NameHex || f.Evidence != "" && x.Evidence != f.Evidence {
			continue
		}
		if f.Evidence == "journal" && (x.Release == nil && x.FileRelease == nil || d.Pages[x.Page].Journal == nil) {
			continue
		}
		return true
	}
	return false
}
