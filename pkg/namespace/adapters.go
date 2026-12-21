package namespace

import (
	"cmp"
	"context"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Node is a decoded directory entry supplied by an image reader. "." may
// describe the layer root. Device is zero only for a 0:0 character node.
// Character and Special never cause a host device or link to be opened.
type Node struct {
	Path   string
	Kind   Kind
	Key    f.Key
	Size   int64
	Device uint64
	Xattrs map[string][]byte
}

const (
	Character Kind = "character"
	Special   Kind = "special"
)

func safeName(name string) bool {
	return fs.ValidPath(name) && name != "." && f.ValidText(name, 4096) && !strings.ContainsAny(name, "\\:") && strings.Count(name, "/") <= 128
}

func prepare(ctx context.Context, nodes []Node) ([]Node, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(nodes) > 100000 {
		return nil, f.ErrBudget
	}
	sorted := slices.Clone(nodes)
	slices.SortFunc(sorted, func(a, b Node) int { return cmp.Compare(a.Path, b.Path) })
	cost := 0
	for i, n := range sorted {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		if n.Size < 0 || n.Path == "." && n.Kind != Directory || n.Path != "." && !safeName(n.Path) || i > 0 && sorted[i-1].Path == n.Path || n.Kind != Character && n.Device != 0 {
			return nil, f.ErrCorrupt
		}
		if n.Kind != File && n.Kind != Directory && n.Kind != Character && n.Kind != Special {
			return nil, f.ErrCorrupt
		}
		cost += len(n.Path)
		if len(n.Xattrs) > 256 {
			return nil, f.ErrBudget
		}
		for k, v := range n.Xattrs {
			if !f.ValidText(k, 255) || len(v) > 65536 {
				return nil, f.ErrCorrupt
			}
			cost += len(k) + len(v)
		}
		if cost > 64<<20 {
			return nil, f.ErrBudget
		}
	}
	return sorted, nil
}

func finish(l Layer) (Layer, error) {
	slices.SortFunc(l.Entries, func(a, b Entry) int { return cmp.Compare(a.Path, b.Path) })
	if _, err := build([]Layer{l}); err != nil {
		return Layer{}, err
	}
	return l, nil
}

// Check an existing origin handle against the same-path provider. This
// adapter accepts Linux FILEID_INO32_GEN with a lower filesystem UUID.
func origin(a []byte) (f.Key, error) {
	if len(a) != 29 || a[0] != 0 || a[1] != 0xfb || a[2] != 29 || a[3]&^byte(1) != 0 || a[4] != 1 {
		return f.Key{}, fmt.Errorf("%w: unsupported overlay origin", f.ErrCorrupt)
	}
	var order binary.ByteOrder = binary.LittleEndian
	if a[3]&1 != 0 {
		order = binary.BigEndian
	}
	vol := hex.EncodeToString(a[5:21])
	ino := order.Uint32(a[21:25])
	if ino == 0 || vol == strings.Repeat("0", 32) {
		return f.Key{}, f.ErrCorrupt
	}
	return f.Key{Volume: vol, Object: strconv.FormatUint(uint64(ino), 10), Generation: strconv.FormatUint(uint64(order.Uint32(a[25:])), 10)}, nil
}

// Overlay interprets an offline Linux OverlayFS layer. Set userXattr only
// for a known userxattr mount. OCI dot-prefixed file names have no magic here.
// Data redirects, verity digests and unknown overlay semantics fail closed.
func Overlay(ctx context.Context, id string, nodes []Node, userXattr bool) (Layer, error) {
	nodes, e := prepare(ctx, nodes)
	if e != nil {
		return Layer{}, e
	}
	prefix := "trusted.overlay."
	if userXattr {
		prefix = "user.overlay."
	}
	l := Layer{ID: id}
	for _, n := range nodes {
		if err := ctx.Err(); err != nil {
			return Layer{}, err
		}
		entry := Entry{Path: n.Path, Key: n.Key, Kind: n.Kind}
		if _, white := n.Xattrs[prefix+"whiteout"]; white {
			if _, meta := n.Xattrs[prefix+"metacopy"]; meta {
				return Layer{}, f.ErrCorrupt
			}
		}
		if n.Kind == Character {
			entry.Kind = Special
			if n.Device == 0 {
				entry = Entry{Path: n.Path, Kind: Whiteout}
			}
		}
		for key, v := range n.Xattrs {
			if !strings.HasPrefix(key, prefix) {
				if strings.HasPrefix(key, "trusted.overlay.") || strings.HasPrefix(key, "user.overlay.") {
					return Layer{}, fmt.Errorf("%w: inconsistent overlay xattr namespace", f.ErrCorrupt)
				}
				continue
			}
			switch strings.TrimPrefix(key, prefix) {
			case "opaque":
				if n.Kind != Directory || len(v) != 1 || v[0] != 'y' && v[0] != 'x' {
					return Layer{}, f.ErrCorrupt
				}
				// 'x' advertises xattr whiteouts. It does not mask lower entries.
				entry.Opaque = v[0] == 'y'
			case "whiteout":
				if n.Kind != File || n.Size != 0 {
					return Layer{}, f.ErrCorrupt
				}
				entry.Kind = Whiteout
				entry.Key = f.Key{}
			case "metacopy":
				if n.Kind != File || len(v) != 0 {
					return Layer{}, fmt.Errorf("%w: unsupported metacopy descriptor", f.ErrCorrupt)
				}
				// A normal Linux userxattr mount does not enable metacopy.
				// A user-controlled xattr must never select the lower file.
				// Keep the name occupied and continue with its siblings.
				if userXattr {
					entry.Kind = UnresolvedFile
				} else {
					entry.MetadataOnly = true
				}
			case "uuid":
				if n.Kind != Directory || n.Path != "." || len(v) != 16 {
					return Layer{}, f.ErrCorrupt
				}
			case "origin", "impure", "nlink", "protattr":
				// Never resolve an origin handle or treat it as stronger path proof.
			default:
				return Layer{}, fmt.Errorf("%w: unsupported overlay attribute", f.ErrCorrupt)
			}
		}
		if entry.MetadataOnly {
			if a, present := n.Xattrs[prefix+"origin"]; present {
				expected, e := origin(a)
				if e != nil {
					return Layer{}, e
				}
				entry.Origin = expected
			}
		}
		if entry.Path == "." {
			l.OpaqueRoot = entry.Opaque
			continue
		}
		l.Entries = append(l.Entries, entry)
	}
	return finish(l)
}

// OCI interprets one complete, unpacked OCI changeset inventory. Whiteouts
// affect lower layers only. A same-layer replacement survives in either order.
// Parents (including implicit archive directories) must be in the inventory.
func OCI(ctx context.Context, id string, nodes []Node) (Layer, error) {
	nodes, e := prepare(ctx, nodes)
	if e != nil {
		return Layer{}, e
	}
	l := Layer{ID: id}
	entries := map[string]Entry{}
	var deleted, opaque []string
	for _, n := range nodes {
		if err := ctx.Err(); err != nil {
			return Layer{}, err
		}
		if n.Path == "." {
			continue
		}
		name := path.Base(n.Path)
		if strings.HasPrefix(name, ".wh.") {
			if n.Kind != File || n.Size != 0 {
				return Layer{}, f.ErrCorrupt
			}
			parent := path.Dir(n.Path)
			if name == ".wh..wh..opq" {
				opaque = append(opaque, parent)
			} else {
				target := strings.TrimPrefix(name, ".wh.")
				if target == "" || target == "." || target == ".." || strings.HasPrefix(target, ".wh.") {
					return Layer{}, f.ErrCorrupt
				}
				deleted = append(deleted, path.Join(parent, target))
			}
			continue
		}
		kind := n.Kind
		if kind == Character {
			kind = Special
		}
		entries[n.Path] = Entry{Path: n.Path, Kind: kind, Key: n.Key}
	}
	for _, p := range deleted {
		r, ok := entries[p]
		if !ok {
			entries[p] = Entry{Path: p, Kind: Whiteout}
		} else if r.Kind == Directory {
			opaque = append(opaque, p)
		}
	}
	for _, p := range opaque {
		if p == "." {
			l.OpaqueRoot = true
			continue
		}
		r, ok := entries[p]
		if !ok || r.Kind != Directory {
			return Layer{}, f.ErrCorrupt
		}
		r.Opaque = true
		entries[p] = r
	}
	for _, entry := range entries {
		l.Entries = append(l.Entries, entry)
	}
	return finish(l)
}
