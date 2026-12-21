package namespace

import (
	"context"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// BindDirectoryMoves is an explicit opt-in for a trusted Linux upper
// inventory and one complete lower inventory. It verifies directory
// redirects before composing the visible view. The result never authorizes
// looking up a name outside the supplied inventories. Bind and Overlay
// keep their existing behavior for callers without this mount information.
func BindDirectoryMoves(ctx context.Context, volume, upperID string, nodes []Node, lower Layer, files map[Reference]f.Object) ([]f.Object, []f.Finding, error) {
	if volume == "" || !f.ValidText(volume, 1024) {
		return nil, nil, f.ErrRange
	}
	upper, moves, e := movingUpper(ctx, upperID, nodes)
	if e != nil {
		return nil, nil, e
	}
	indexes, e := build([]Layer{upper, lower})
	if e != nil {
		return nil, nil, e
	}
	moved, issues, e := projectDirectories(ctx, indexes, moves)
	if e != nil {
		return nil, nil, e
	}
	rows, e := compose(ctx, indexes)
	if e != nil {
		return nil, nil, e
	}
	for i := range rows {
		r := &rows[i]
		if r.Kind != File || r.Visibility != f.Visible || r.Data == nil || r.Data.Layer != lower.ID {
			continue
		}
		if note, ok := moved[r.Path]; ok {
			r.Reason = note
		}
	}
	objects, e := bind(ctx, volume, rows, files)
	if e != nil {
		return nil, nil, e
	}
	return objects, issues, nil
}

type directoryMove struct {
	from, to string
	want     f.Key
}

// Relative redirects hold a single basename. A leading slash denotes
// the root of the authorized lower inventory, never the host root.
func moveSource(dst string, attr []byte) (string, error) {
	s := string(attr)
	if len(s) == 0 || len(s) > 256 || strings.ContainsRune(s, '\uFFFD') {
		return "", f.ErrCorrupt
	}
	if s[0] == '/' {
		s = s[1:]
	} else {
		if strings.Contains(s, "/") || len(s) > 255 {
			return "", f.ErrCorrupt
		}
		if parent := path.Dir(dst); parent != "." {
			s = parent + "/" + s
		}
	}
	if !safeName(s) {
		return "", f.ErrCorrupt
	}
	for _, part := range strings.Split(s, "/") {
		if len(part) > 255 {
			return "", f.ErrCorrupt
		}
	}
	return s, nil
}

func movingUpper(ctx context.Context, id string, nodes []Node) (Layer, []directoryMove, error) {
	sorted, e := prepare(ctx, nodes)
	if e != nil {
		return Layer{}, nil, e
	}
	const key = "trusted.overlay.redirect"
	var moves []directoryMove
	paths := map[string]bool{}
	for i, n := range sorted {
		raw, ok := n.Xattrs[key]
		if !ok {
			continue
		}
		if n.Kind != Directory || n.Path == "." {
			return Layer{}, nil, f.ErrCorrupt
		}
		if len(moves) >= 96 {
			return Layer{}, nil, f.ErrBudget
		}
		from, e := moveSource(n.Path, raw)
		if e != nil {
			return Layer{}, nil, e
		}
		for _, p := range []string{from, n.Path} {
			if paths[p] {
				return Layer{}, nil, f.ErrCorrupt
			}
			paths[p] = true
		}
		// A missing or unsupported origin is not sufficient to authorize a
		// projection. Keep independently readable upper entries in that case.
		want, _ := origin(n.Xattrs["trusted.overlay.origin"])
		moves = append(moves, directoryMove{from, n.Path, want})
		sorted[i].Xattrs = maps.Clone(n.Xattrs)
		delete(sorted[i].Xattrs, key)
	}
	// Distinct, disjoint roots rule out chains, cycles and nesting.
	for name := range paths {
		for p := path.Dir(name); p != "."; p = path.Dir(p) {
			if paths[p] {
				return Layer{}, nil, f.ErrCorrupt
			}
		}
	}
	upper, e := Overlay(ctx, id, sorted, false)
	if e != nil {
		return Layer{}, nil, e
	}
	return upper, moves, nil
}

func projectDirectories(ctx context.Context, all []index, moves []directoryMove) (map[string]string, []f.Finding, error) {
	high, low := &all[0], &all[1]
	var issues []f.Finding
	ready := map[string]directoryMove{}
	for _, m := range moves {
		if e := ctx.Err(); e != nil {
			return nil, nil, e
		}
		dest, src := high.lookup[m.to], low.lookup[m.from]
		if high.lookup[m.from].Kind != Whiteout || dest.Kind != Directory {
			return nil, nil, fmt.Errorf("%w: directory move lacks its source whiteout", f.ErrCorrupt)
		}
		_, occupied := low.lookup[m.to]
		why := ""
		switch {
		case high.hidesDescendant(m.to) || dest.Opaque || high.hidesDescendant(m.from):
			why = "masked ancestor or opaque target"
		case occupied:
			why = "lower destination already present"
		case low.layer.Missing || src.Kind != Directory:
			why = "lower directory unavailable"
		case !validOrigin(m.want) || src.Key != m.want:
			why = "unverified lower UUID, inode or generation"
		}
		if why != "" {
			// Prevent a metacopy looking through the destination to an
			// unrelated lower file, even with a matching name and size.
			dest.Opaque = true
			high.lookup[m.to] = dest
			issues = append(issues, f.Finding{Check: "overlay directory redirect", Result: "withheld", Reason: fmt.Sprintf("%.128s: %s", m.to, why)})
			continue
		}
		ready[m.from] = m
	}
	if len(ready) == 0 {
		return nil, issues, nil
	}
	notes := map[string]string{}
	// Keep original hidden names for evidence. Bind never borrows their
	// export authority. Project each subtree through one confirmed move.
	original := low.layer.Entries
	low.layer.Entries = slices.Clone(original)
	budget := int64(256 << 20)
	for _, entry := range original {
		if e := ctx.Err(); e != nil {
			return nil, nil, e
		}
		for parent := entry.Path; parent != "."; parent = path.Dir(parent) {
			budget -= int64(len(parent))
			if budget < 0 {
				return nil, nil, f.ErrBudget
			}
			m, ok := ready[parent]
			if !ok {
				continue
			}
			if len(low.layer.Entries) >= 100000-len(high.layer.Entries) {
				return nil, nil, f.ErrBudget
			}
			name := m.to + entry.Path[len(m.from):]
			budget -= int64(len(name))
			if budget < 0 {
				return nil, nil, f.ErrBudget
			}
			if !safeName(name) {
				return nil, nil, f.ErrCorrupt
			}
			if _, exists := low.lookup[name]; exists {
				return nil, nil, f.ErrCorrupt
			}
			entry.Path = name
			low.lookup[name] = entry
			low.layer.Entries = append(low.layer.Entries, entry)
			notes[name] = fmt.Sprintf("verified directory redirect from %.128s, UUID %s inode %s generation %s", m.from, m.want.Volume, m.want.Object, m.want.Generation)
			break
		}
	}
	return notes, issues, nil
}
