// Package graph validates named storage dependencies before any content I/O.
package graph

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"sort"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

const Version = "graph/1"
const maxMembers = 256
const maxLayers = 1024

// A view version is derived from the ordered input versions and all mapping
// parameters. Equal logical lengths cannot establish identical provenance.
func version(v any) string {
	b, _ := json.Marshal(v)
	h := sha256.Sum256(b)
	return Version + "/" + hex.EncodeToString(h[:])
}

func validName(name string) bool {
	if len(name) == 0 || len(name) > 64 {
		return false
	}
	for i, r := range name {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || i > 0 && (r == '-' || r == '_' || r == '.') {
			continue
		}
		return false
	}
	return true
}

// View protects the descriptor from aliasing and masks internal helper edges.
type View struct {
	desc   c.ViewDescriptor
	reader content.View
}

func (v *View) Descriptor() c.ViewDescriptor {
	d := v.desc
	d.Parents = slices.Clone(d.Parents)
	return d
}
func (v *View) Read(ctx context.Context, w c.Span, emit func(content.Piece) error) error {
	if !v.desc.Read.Contains(w) {
		return c.ErrRange
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if v.reader == nil {
		return c.ErrGrant
	}
	return v.reader.Read(ctx, w, emit)
}

type Result struct {
	Target      content.View
	Ordered     []c.LayerSpec
	Descriptors []c.ViewDescriptor
}

// Compose accepts already authorized, zero-based views. The order of layer
// declarations and of the input map is irrelevant. Edge order is significant.
func Compose(inputs map[string]content.View, layers []c.LayerSpec, target string) (Result, error) {
	return compose(inputs, layers, target, nil, nil)
}
func compose(inputs map[string]content.View, layers []c.LayerSpec, target string, ports []c.Binding, resolver *Resolver) (Result, error) {
	var r Result
	if len(inputs) == 0 || len(inputs) > maxMembers || len(layers) > maxLayers || !validName(target) {
		return r, c.ErrRange
	}
	built := make(map[string]content.View)
	names := make([]string, 0, len(inputs))
	heights := make(map[string]int)
	for name, v := range inputs {
		if !validName(name) || v == nil {
			return Result{}, c.ErrRange
		}
		d := v.Descriptor()
		if name != d.ID || d.Version == "" || !d.Read.Valid() || d.Read.Offset != 0 {
			return Result{}, c.ErrRange
		}
		names = append(names, name)
		built[name] = v
		heights[name] = 1
	}
	sort.Strings(names)
	for _, name := range names {
		r.Descriptors = append(r.Descriptors, inputs[name].Descriptor())
	}
	defs := map[string]c.LayerSpec{}
	edges := 0
	for _, s := range layers {
		if !validName(s.ID) || built[s.ID] != nil || defs[s.ID].ID != "" {
			return Result{}, fmt.Errorf("%w: invalid or duplicate layer ID", c.ErrGrant)
		}
		if len(s.Inputs) == 0 || len(s.Inputs) > maxMembers {
			return Result{}, c.ErrRange
		}
		edges += len(s.Inputs)
		if edges > 4096 {
			return Result{}, c.ErrBudget
		}
		if s.Kind == "md" && s.Length == 0 && (s.ID != target || len(ports) > 0) {
			return Result{}, fmt.Errorf("%w: nested MD view requires length", c.ErrGrant)
		}
		owned, err := cloneLayer(s)
		if err != nil {
			return Result{}, err
		}
		defs[s.ID] = owned
	}
	visited := map[string]bool{}
	active := map[string]bool{}
	var build func(string, int) (content.View, error)
	build = func(id string, depth int) (content.View, error) {
		if depth > 32 {
			return nil, c.ErrBudget
		}
		if active[id] {
			return nil, fmt.Errorf("%w: cycle at %s", c.ErrGrant, id)
		}
		visited[id] = true
		if v := built[id]; v != nil {
			return v, nil
		}
		s, ok := defs[id]
		if !ok {
			return nil, fmt.Errorf("%w: unknown storage input", c.ErrGrant)
		}
		active[id] = true
		used := map[string]bool{}
		var parents []content.View
		var versions []string
		for _, name := range s.Inputs {
			if used[name] {
				return nil, fmt.Errorf("%w: duplicate input on %s", c.ErrGrant, id)
			}
			used[name] = true
			p, e := build(name, depth+1)
			if e != nil {
				return nil, e
			}
			parents = append(parents, p)
			versions = append(versions, p.Descriptor().Version)
			heights[id] = max(heights[id], heights[name]+1)
			if heights[id] > 32 {
				return nil, c.ErrBudget
			}
		}
		d := c.ViewDescriptor{ID: id, Parents: slices.Clone(s.Inputs), Kind: s.Kind, Version: version(struct {
			Spec     c.LayerSpec
			Versions []string
		}{s, versions})}
		var v content.View
		var e error
		if s.Kind == "md" {
			v, e = resolver.mdLayer(d, s, parents)
		} else {
			v, e = layer(d, s, parents)
		}
		if e != nil {
			return nil, fmt.Errorf("storage view %s: %w", id, e)
		}
		active[id] = false
		built[id] = v
		r.Ordered = append(r.Ordered, s)
		r.Descriptors = append(r.Descriptors, v.Descriptor())
		return v, nil
	}
	targetView, e := build(target, 1)
	if e != nil {
		return Result{}, e
	}
	for _, port := range ports {
		if _, e = build(port.View, 1); e != nil {
			return Result{}, e
		}
	}
	if len(visited) != len(inputs)+len(layers) {
		return Result{}, fmt.Errorf("%w: unused storage inputs or layers", c.ErrGrant)
	}
	r.Target, e = attach(targetView, ports, built)
	if e != nil {
		return Result{}, e
	}
	return r, nil
}

func layer(d c.ViewDescriptor, s c.LayerSpec, parents []content.View) (content.View, error) {
	if s.Kind != "slice" && (s.Offset != 0 || s.Length != 0) || s.Kind != "stripe" && s.Chunk != 0 {
		return nil, c.ErrRange
	}
	var parts []content.Segment
	switch s.Kind {
	case "slice":
		if len(parents) != 1 || !(parents[0].Descriptor().Read.Contains(c.Span{Offset: s.Offset, Length: s.Length})) {
			return nil, c.ErrRange
		}
		d.Read = c.Span{Length: s.Length}
		parts = []content.Segment{{Logical: d.Read, Physical: s.Offset, State: c.Data, Parent: parents[0]}}
	case "linear", "stripe":
		if len(parents) < 2 {
			return nil, c.ErrRange
		}
		for _, p := range parents {
			length := p.Descriptor().Read.Length
			if length > math.MaxInt64-d.Read.Length {
				return nil, c.ErrRange
			}
			if s.Kind == "stripe" {
				if s.Chunk < 512 || s.Chunk > 64<<20 || s.Chunk%512 != 0 || length%s.Chunk != 0 || length != parents[0].Descriptor().Read.Length {
					return nil, c.ErrRange
				}
			} else {
				parts = append(parts, content.Segment{Logical: c.Span{Offset: d.Read.Length, Length: length}, Parent: p, State: c.Data})
			}
			d.Read.Length += length
		}
		if s.Kind == "stripe" {
			return &View{d, &stripe{desc: d, chunk: s.Chunk, parents: parents}}, nil
		}
	default:
		return nil, fmt.Errorf("%w: unsupported storage mapping", c.ErrGrant)
	}
	m, err := content.NewMapped(d, parts)
	if err != nil {
		return nil, err
	}
	return &View{d, m}, nil
}

// stripe maps only the requested portion of each row. A missing input
// remains missing. Physical provenance is always supplied by the leaf.
type stripe struct {
	desc    c.ViewDescriptor
	chunk   int64
	parents []content.View
}

func (s *stripe) Descriptor() c.ViewDescriptor {
	d := s.desc
	d.Parents = slices.Clone(d.Parents)
	return d
}
func (s *stripe) Read(ctx context.Context, w c.Span, emit func(content.Piece) error) error {
	if !s.desc.Read.Contains(w) {
		return c.ErrRange
	}
	n := int64(len(s.parents))
	for at := w.Offset; at < w.End(); {
		if e := ctx.Err(); e != nil {
			return e
		}
		unit, delta := at/s.chunk, at%s.chunk
		pos := (unit/n)*s.chunk + delta
		length := min(w.End()-at, s.chunk-delta)
		src := c.Span{Offset: pos, Length: length}
		next := src.Offset
		e := s.parents[unit%n].Read(ctx, src, func(p content.Piece) error {
			if p.Offset != next || !src.Contains(p.Span) {
				return c.ErrCorrupt
			}
			next = p.End()
			p.Offset = at + (p.Offset - pos)
			return emit(p)
		})
		if e != nil {
			return e
		}
		if next != src.End() {
			return c.ErrCorrupt
		}
		at += length
	}
	return nil
}
