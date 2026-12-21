// Package namespace combines normalized directory evidence without mounting
// filesystems. Adapters translate native xattrs and OCI markers before merging.
package namespace

import (
	"context"
	"fmt"
	"path"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type Kind string

const (
	File      Kind = "file"
	Directory Kind = "directory"
	Whiteout  Kind = "whiteout"
	// UnresolvedFile occupies this name, but the layer cannot establish
	// the file's content. It cannot serve a higher metadata-only file.
	// Compose reports a File with no Data, retaining the losing names.
	UnresolvedFile Kind = "unresolved_file"
)

// Entry describes one name in a complete layer inventory. Each non-root
// parent directory must be present in that layer. Whiteouts have no object.
type Entry struct {
	Path         string
	Kind         Kind
	Key          f.Key
	Opaque       bool
	MetadataOnly bool
	Redirect     string
	// Origin is an optional lower file identity for a metacopy. It is never followed as a path.
	Origin f.Key
}
type Layer struct {
	ID         string
	Missing    bool
	OpaqueRoot bool
	Entries    []Entry
}
type Reference struct {
	Layer string
	Key   f.Key
}
type Resolution struct {
	Path       string
	Kind       Kind
	Visibility string
	Reason     string
	Metadata   Reference
	Data       *Reference
}

type index struct {
	layer  Layer
	lookup map[string]Entry
}

func build(layers []Layer) ([]index, error) {
	if len(layers) == 0 || len(layers) > 128 {
		return nil, f.ErrRange
	}
	total := 0
	ids := map[string]bool{}
	var out []index
	for _, l := range layers {
		if l.ID == "" || !f.ValidText(l.ID, 256) || ids[l.ID] || l.Missing && (len(l.Entries) != 0 || l.OpaqueRoot) {
			return nil, f.ErrCorrupt
		}
		ids[l.ID] = true
		if len(l.Entries) > 100000-total {
			return nil, f.ErrBudget
		}
		total += len(l.Entries)
		idx := index{layer: l, lookup: make(map[string]Entry, len(l.Entries))}
		for _, e := range l.Entries {
			if !safeName(e.Path) {
				return nil, f.ErrCorrupt
			}
			if _, ok := idx.lookup[e.Path]; ok {
				return nil, f.ErrCorrupt
			}
			if e.Kind != File && e.Kind != Directory && e.Kind != Whiteout && e.Kind != Special && e.Kind != UnresolvedFile {
				return nil, f.ErrCorrupt
			}
			if e.Kind != Whiteout && (e.Key.Volume == "" || e.Key.Object == "") {
				return nil, f.ErrCorrupt
			}
			for _, v := range []string{e.Key.Volume, e.Key.Object, e.Key.Tree, e.Key.Generation, e.Key.Stream, e.Key.Snapshot, e.Key.StorageVersion} {
				if !f.ValidText(v, 1024) {
					return nil, f.ErrCorrupt
				}
			}
			if e.Opaque && e.Kind != Directory || e.MetadataOnly && e.Kind != File {
				return nil, f.ErrCorrupt
			}
			if e.Origin != (f.Key{}) && (!e.MetadataOnly || !validOrigin(e.Origin)) {
				return nil, f.ErrCorrupt
			}
			if e.Redirect != "" {
				return nil, fmt.Errorf("%w: resolve redirect inside authorized layer before composition", f.ErrCorrupt)
			}
			idx.lookup[e.Path] = e
		}
		for _, e := range l.Entries {
			parent := path.Dir(e.Path)
			if parent != "." && idx.lookup[parent].Kind != Directory {
				return nil, f.ErrCorrupt
			}
		}
		out = append(out, idx)
	}
	return out, nil
}

// hidesDescendant tests ancestors, not the target itself. An opaque directory
// hides lower descendants but leaves its own children visible.
func (i index) hidesDescendant(name string) bool {
	if i.layer.OpaqueRoot {
		return true
	}
	for p := path.Dir(name); p != "."; p = path.Dir(p) {
		if e, ok := i.lookup[p]; ok && (e.Kind != Directory || e.Opaque) {
			return true
		}
	}
	return false
}

func validOrigin(o f.Key) bool {
	return o.Volume != "" && o.Object != "" && o.Generation != "" && f.ValidText(o.Volume, 1024) && f.ValidText(o.Object, 1024) && f.ValidText(o.Generation, 1024) && o.Tree == "" && o.Snapshot == "" && o.Stream == "" && o.StorageVersion == ""
}

func provider(layers []index, name string, want f.Key) *Reference {
	for _, idx := range layers {
		if idx.layer.Missing {
			return nil
		}
		if e, ok := idx.lookup[name]; ok {
			if e.Kind != File {
				return nil
			}
			if want != (f.Key{}) && (e.Key.Volume != want.Volume || e.Key.Object != want.Object || e.Key.Generation != want.Generation) {
				return nil
			}
			if !e.MetadataOnly {
				return &Reference{Layer: idx.layer.ID, Key: e.Key}
			}
			want = e.Origin
		}
		if idx.hidesDescendant(name) {
			return nil
		}
	}
	return nil
}

// Compose accepts highest-priority layer first. It preserves losing entries
// and separates the metadata owner from the data provider. A missing layer
// prevents an unsupported claim of visibility. Nothing is fetched by path.
func Compose(layers []Layer) ([]Resolution, error) {
	return ComposeContext(context.Background(), layers)
}

// ComposeContext bounds cross-layer work and stops between entries.
func ComposeContext(ctx context.Context, layers []Layer) ([]Resolution, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	all, e := build(layers)
	if e != nil {
		return nil, e
	}
	return compose(ctx, all)
}

func compose(ctx context.Context, all []index) ([]Resolution, error) {
	var out []Resolution
	budget := int64(256 << 20)
	for i, idx := range all {
		for _, entry := range idx.layer.Entries {
			if e := ctx.Err(); e != nil {
				return nil, e
			}
			// Bound byte work even for deep path inventories on many layers.
			cost := int64(len(entry.Path)) * int64(i+1)
			if entry.MetadataOnly {
				cost += int64(len(entry.Path)) * int64(len(all)-i)
			}
			budget -= cost
			if budget < 0 {
				return nil, f.ErrBudget
			}
			r := Resolution{Path: entry.Path, Kind: entry.Kind, Metadata: Reference{Layer: idx.layer.ID, Key: entry.Key}, Visibility: f.Visible, Reason: "highest visible entry"}
			if entry.Kind == Whiteout {
				r.Visibility = f.Hidden
				r.Reason = "whiteout marker"
			} else {
				for _, above := range all[:i] {
					if above.layer.Missing {
						r.Visibility = f.Unknown
						r.Reason = "missing higher layer"
						break
					}
					if _, ok := above.lookup[entry.Path]; ok {
						r.Visibility = f.Hidden
						r.Reason = "higher entry or whiteout"
						break
					}
					if above.hidesDescendant(entry.Path) {
						r.Visibility = f.Hidden
						r.Reason = "masked ancestor"
						break
					}
				}
			}
			if entry.Kind == UnresolvedFile {
				r.Kind = File
				if r.Visibility == f.Visible {
					r.Visibility = f.Unknown
					r.Reason = "file data source unsupported by the layer configuration"
				}
			} else if entry.Kind == File {
				if !entry.MetadataOnly {
					data := r.Metadata
					r.Data = &data
				} else {
					if !idx.hidesDescendant(entry.Path) {
						r.Data = provider(all[i+1:], entry.Path, entry.Origin)
					}
					if r.Data == nil && r.Visibility == f.Visible {
						r.Visibility = f.Unknown
						r.Reason = "unresolved data provider"
					}
				}
			}
			out = append(out, r)
		}
	}
	return out, nil
}
