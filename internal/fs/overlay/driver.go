// Package overlay consumes an authorized layer order and independent image
// views. It never walks host directories, mounts or follows links.
package overlay

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"github.com/zorrozou/dre/internal/fs/ext4"
	"github.com/zorrozou/dre/internal/fs/ocitar"
	"github.com/zorrozou/dre/internal/manifest"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	n "github.com/zorrozou/dre/pkg/namespace"
)

type Driver struct{}

var _ f.MultiDevice = Driver{}

const version = "dre-overlay/1"
const maxSize = 64 << 10

type layer struct {
	ID     string `json:"id"`
	Member string `json:"member"`
	Root   string `json:"root"`
	DiffID string `json:"diff_id,omitempty"`
}
type order struct {
	Format      string  `json:"format"`
	Mode        string  `json:"mode"`
	RedirectDir bool    `json:"redirect_dir,omitempty"`
	Layers      []layer `json:"layers"`
}

func (Driver) Spec() f.Spec { return f.Spec{Name: "overlay", Version: "4"} }
func (Driver) ValidateMembers(slots []f.Slot) error {
	if len(slots) < 2 || len(slots) > 129 {
		return f.ErrRange
	}
	used := map[string]bool{}
	for _, m := range slots {
		if used[m.ID] || m.ID == "" || m.Size <= 0 {
			return f.ErrRange
		}
		used[m.ID] = true
		if m.ID == "data" {
			if m.Role != "data" || m.Missing || m.Size > maxSize {
				return f.ErrRange
			}
		} else if m.Role != "ext4" && m.Role != "oci-tar" {
			return f.ErrRange
		}
	}
	if !used["data"] {
		return f.ErrRange
	}
	return nil
}
func validID(s string) bool {
	return len(s) > 0 && len(s) <= 64 && strings.Trim(s, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_") == ""
}

func (o order) valid(v f.Volume) bool {
	if o.Format != version || o.Mode != "trusted" && o.Mode != "user" && o.Mode != "oci" || len(o.Layers) < 1 || len(o.Layers) < 2 && o.Mode != "oci" || len(o.Layers) > 128 {
		return false
	}
	used := map[string]bool{}
	if o.RedirectDir && (o.Mode != "trusted" || len(o.Layers) != 2) {
		return false
	}
	roots := map[string][]string{}
	for _, l := range o.Layers {
		if !validID(l.ID) || used[l.ID] || l.Member == "data" || !fs.ValidPath(l.Root) || !f.ValidText(l.Root, 4096) || strings.ContainsAny(l.Root, "\\:") || strings.ContainsRune(l.Root, '\uFFFD') || strings.Count(l.Root, "/") > 128 {
			return false
		}
		m, ok := v.Member(l.Member)
		if !ok {
			return false
		}
		if o.Mode == "oci" {
			if m.Role != "oci-tar" || l.Root != "." || l.DiffID != "" && !ocitar.ValidDiffID(l.DiffID) {
				return false
			}
		} else if m.Role != "ext4" || l.DiffID != "" {
			return false
		}
		for _, prev := range roots[l.Member] {
			if prev == "." || l.Root == "." || prev == l.Root || strings.HasPrefix(prev, l.Root+"/") || strings.HasPrefix(l.Root, prev+"/") {
				return false
			}
		}
		used[l.ID] = true
		roots[l.Member] = append(roots[l.Member], l.Root)
	}
	return len(roots)+1 == len(v.Members())
}

func detect(ctx context.Context, v f.Volume) (order, f.Probe, error) {
	var o order
	p := f.Probe{Reason: "no complete overlay layer manifest"}
	var slots []f.Slot
	for _, m := range v.Members() {
		slots = append(slots, f.Slot{ID: m.ID, Role: m.Role, Size: m.Size, Missing: m.View == nil})
	}
	if err := (Driver{}).ValidateMembers(slots); err != nil {
		return o, p, err
	}
	m, _ := v.Member("data")
	raw, ok, e := f.Exact(ctx, m.View, 0, m.Size)
	if e != nil {
		return o, p, e
	}
	if !ok {
		return order{}, p, fmt.Errorf("incomplete overlay layer manifest: %w", f.ErrGap)
	}
	if manifest.Decode(raw, &o) != nil || !o.valid(v) {
		return order{}, p, fmt.Errorf("invalid overlay layer manifest or member binding: %w", f.ErrCorrupt)
	}
	sum := sha256.Sum256(raw)
	p = f.Probe{VolumeID: hex.EncodeToString(sum[:]), Matched: true, Reason: fmt.Sprintf("%s, %s, %d layers in explicit order", version, o.Mode, len(o.Layers))}
	return o, p, nil
}
func (Driver) Probe(ctx context.Context, v f.Volume) (f.Probe, error) {
	_, p, e := detect(ctx, v)
	return p, e
}

type scanner struct {
	files  []f.Object
	issues []f.Finding
}

func read(ctx context.Context, o order, l layer, m f.Member) (n.Layer, map[f.Key]f.Object, error) {
	if m.View == nil {
		return n.Layer{}, nil, f.ErrGap
	}
	if o.Mode == "oci" {
		return ocitar.Inventory(ctx, m, l.ID, l.DiffID)
	}
	nodes, files, e := ext4.Inventory(ctx, m, l.Root)
	if e != nil {
		return n.Layer{}, nil, e
	}
	act, e := n.Overlay(ctx, l.ID, nodes, o.Mode == "user")
	return act, files, e
}
func (Driver) Open(ctx context.Context, v f.Volume, p f.Probe) (f.Scanner, error) {
	o, actual, e := detect(ctx, v)
	if e != nil {
		return nil, e
	}
	if actual != p || !p.Matched || p.Unsupported != "" {
		return nil, f.ErrCorrupt
	}
	s := &scanner{}
	var layers []n.Layer
	objects := map[n.Reference]f.Object{}
	count, runs := 0, 0
	var upper []n.Node
	for i, l := range o.Layers {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		m, _ := v.Member(l.Member)
		var inv n.Layer
		var byKey map[f.Key]f.Object
		var err error
		if o.RedirectDir && i == 0 {
			if m.View == nil {
				err = f.ErrGap
			} else {
				upper, byKey, err = ext4.Inventory(ctx, m, l.Root)
			}
			inv = n.Layer{ID: l.ID}
		} else {
			inv, byKey, err = read(ctx, o, l, m)
		}
		if err != nil {
			if !errors.Is(err, f.ErrGap) && !errors.Is(err, f.ErrCorrupt) && !errors.Is(err, f.ErrRange) {
				return nil, err
			}
			// An unreadable layer could hide any lower entry. Keep the gap in
			// place instead of continuing as though the inventory were empty.
			inv = n.Layer{ID: l.ID, Missing: true}
			s.issues = append(s.issues, f.Finding{Check: "layer inventory", Result: "unknown", Reason: fmt.Sprintf("layer %s unavailable or unsupported: %v", l.ID, err)})
		} else {
			if o.Mode == "user" {
				// One diagnostic per affected layer keeps the batch within
				// the 128-issue limit even for large directories.
				unknown := 0
				for j, entry := range inv.Entries {
					if j%256 == 0 {
						if err := ctx.Err(); err != nil {
							return nil, err
						}
					}
					if entry.Kind == n.UnresolvedFile {
						unknown++
					}
				}
				if unknown != 0 {
					s.issues = append(s.issues, f.Finding{Check: "user.overlay.metacopy", Result: "withheld", Reason: fmt.Sprintf("layer %s has %d file names with no supported data source under userxattr", l.ID, unknown)})
				}
			}
			for key, body := range byKey {
				runs += len(body.Runs)
				if runs > 1<<19 {
					return nil, f.ErrBudget
				}
				objects[n.Reference{Layer: l.ID, Key: key}] = body
			}
		}
		count += len(inv.Entries)
		if count > 100000 {
			return nil, f.ErrBudget
		}
		layers = append(layers, inv)
	}
	if o.RedirectDir && !layers[0].Missing {
		var issues []f.Finding
		s.files, issues, e = n.BindDirectoryMoves(ctx, p.VolumeID, layers[0].ID, upper, layers[1], objects)
		if errors.Is(e, f.ErrCorrupt) {
			// A malformed higher inventory cannot be treated as empty.
			layers[0].Missing = true
			s.issues = append(s.issues, f.Finding{Check: "overlay directory redirect", Result: "withheld", Reason: "invalid upper layer or unsupported directory move"})
			s.files, e = n.Bind(ctx, p.VolumeID, layers, objects)
		} else {
			s.issues = append(s.issues, issues...)
		}
	} else {
		s.files, e = n.Bind(ctx, p.VolumeID, layers, objects)
	}
	if e != nil {
		return nil, e
	}
	return s, nil
}
func (s *scanner) Next(ctx context.Context, cursor uint64, limit int) (f.Batch, error) {
	return (f.ObjectList{Objects: s.files, Issues: s.issues, Mode: f.ByObjects}).Next(ctx, cursor, limit)
}

func (Driver) Features() f.Features { return f.Features{Live: true, MergedNamespace: true} }
