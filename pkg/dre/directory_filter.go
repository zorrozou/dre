package dre

import (
	"encoding/hex"
	"unicode/utf8"

	"github.com/zorrozou/dre/pkg/names"
)

// DirectoryHintFilter selects whole rows of an already resolved diagnostic
// view. All nonempty fields must match. State describes the displayed row,
// whereas Evidence and the raw name select a supporting entry of that row.
// These options cannot confer authority to read or export file contents.
type DirectoryHintFilter struct {
	Name       string `json:"name,omitempty"`
	NameHex    string `json:"name_hex,omitempty"`
	Object     string `json:"object,omitempty"`
	Parent     string `json:"parent,omitempty"`
	Kind       string `json:"kind,omitempty"`
	State      string `json:"state,omitempty"`
	NameSource string `json:"name_source,omitempty"`
	Evidence   string `json:"evidence,omitempty"`
}

// Return a private copy with one canonical byte representation. Display
// substitutions, case folding and Unicode normalization are never lookup keys.
func normalizeDirectoryFilter(q *DirectoryHintFilter) (DirectoryHintFilter, error) {
	var zero DirectoryHintFilter
	if q == nil {
		return zero, nil
	}
	f := *q
	if f == zero || f.Object != "" && !directoryIdentifier(f.Object) || f.Parent != "" && !directoryIdentifier(f.Parent) ||
		f.Kind != "" && f.Kind != "file" && f.Kind != "directory" && f.Kind != "unknown" ||
		f.State != "" && f.State != "active" && f.State != "released" && f.State != "allocated" && f.State != "deleted" ||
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

func (f DirectoryHintFilter) matches(row DirectoryTreeRow, d *DirectoryReport) bool {
	if f.Object != "" && f.Object != row.Object || f.Parent != "" && f.Parent != row.Parent ||
		f.Kind != "" && f.Kind != row.Kind || f.State != "" && f.State != row.State ||
		f.NameSource != "" && f.NameSource != row.NameSource {
		return false
	}
	if f.NameHex == "" && f.Evidence == "" {
		return true
	}
	for _, i := range row.EntryRefs {
		x := d.Entries[i]
		if f.NameHex != "" && x.NameHex != f.NameHex || f.Evidence != "" && x.Evidence != f.Evidence {
			continue
		}
		if f.Evidence == "journal" && (x.Release == nil || d.Pages[x.Page].Journal == nil) {
			continue
		}
		return true
	}
	return false
}
