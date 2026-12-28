// Package ocitar locates uncompressed image-layer files without unpacking
// them. Payload positions remain relative to one authorized member.
package ocitar

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"path"
	"strconv"
	"strings"

	"github.com/zorrozou/dre/internal/tarrecord"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	n "github.com/zorrozou/dre/pkg/namespace"
)

const record = tarrecord.Block
const maxHeaders = 100000
const maxMetadata = tarrecord.MaxMetadata

func get(ctx context.Context, m f.Member, at, size int64) ([]byte, error) {
	p, ok, err := f.Exact(ctx, m.View, at, size)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, f.ErrGap
	}
	return p, nil
}
func align(n int64) (int64, error) {
	size, ok := tarrecord.Align(n)
	if !ok {
		return 0, f.ErrRange
	}
	return size, nil
}
func checkTail(ctx context.Context, m f.Member, from int64) error {
	if from > m.Size-2*record {
		return f.ErrCorrupt
	}
	for at := from + record; at < m.Size; {
		n := min(m.Size-at, int64(maxMetadata))
		p, err := get(ctx, m, at, n)
		if err != nil {
			return err
		}
		if !tarrecord.Empty(p) {
			return f.ErrCorrupt
		}
		at += n
	}
	return nil
}

// OCI still requires the complete tail to be zero, including record padding.
func header(ctx context.Context, m f.Member, at int64) (*tar.Header, int64, error) {
	parsed, err := tarrecord.Read(func(off, n int64) ([]byte, error) {
		if off > m.Size-at {
			return nil, f.ErrGap
		}
		return get(ctx, m, at+off, n)
	})
	switch err {
	case nil:
	case tarrecord.ErrLimit:
		return nil, 0, f.ErrBudget
	case tarrecord.ErrHeader:
		return nil, 0, f.ErrCorrupt
	case tarrecord.ErrType:
		return nil, 0, fmt.Errorf("%w: unsupported archive item", f.ErrCorrupt)
	default:
		return nil, 0, err
	}
	if parsed.Header == nil {
		return nil, 0, checkTail(ctx, m, at)
	}
	return parsed.Header, at + parsed.Data, nil
}

func clean(name string, directory bool) (string, error) {
	if directory {
		name = strings.TrimSuffix(name, "/")
	}
	name = strings.TrimPrefix(name, "./")
	if !fs.ValidPath(name) || !directory && name == "." || !f.ValidText(name, 4096) || strings.ContainsAny(name, "\\:") || strings.Count(name, "/") > 128 {
		return "", f.ErrCorrupt
	}
	return name, nil
}

func ValidDiffID(want string) bool {
	if !strings.HasPrefix(want, "sha256:") || len(want) != 71 || strings.ToLower(want) != want {
		return false
	}
	_, err := hex.DecodeString(want[7:])
	return err == nil
}

func verify(ctx context.Context, m f.Member, want string) error {
	if !ValidDiffID(want) {
		return f.ErrCorrupt
	}
	hash := sha256.New()
	pos := int64(0)
	err := m.View.Read(ctx, f.Span{Length: m.Size}, func(x f.Piece) error {
		if x.Offset != pos || int64(len(x.Bytes)) != x.Length {
			return f.ErrGap
		}
		hash.Write(x.Bytes)
		pos += x.Length
		return nil
	})
	if err != nil {
		return err
	}
	if pos != m.Size || "sha256:"+hex.EncodeToString(hash.Sum(nil)) != want {
		return fmt.Errorf("%w: uncompressed layer DiffID mismatch", f.ErrCorrupt)
	}
	return nil
}

type archive struct {
	volume string
	nodes  map[string]n.Node
	files  map[f.Key]f.Object
	links  map[string]string
	cost   int
}

func (a *archive) add(x n.Node) error {
	if len(a.nodes) >= maxHeaders {
		return f.ErrBudget
	}
	if _, dup := a.nodes[x.Path]; dup {
		return f.ErrCorrupt
	}
	a.cost += len(x.Path)
	if a.cost > 32<<20 {
		return f.ErrBudget
	}
	a.nodes[x.Path] = x
	return nil
}
func (a *archive) record(m f.Member, h *tar.Header, at int64, checked bool) error {
	p, e := clean(h.Name, h.Typeflag == tar.TypeDir)
	if e != nil {
		return e
	}
	key := f.Key{Volume: a.volume, Object: strconv.FormatInt(at-record, 10)}
	x := n.Node{Key: key, Path: p, Size: h.Size}
	marker := strings.HasPrefix(path.Base(p), ".wh.")
	if marker && (h.Typeflag != tar.TypeReg || h.Size != 0) {
		return f.ErrCorrupt
	}
	switch h.Typeflag {
	case tar.TypeDir:
		x.Kind = n.Directory
	case tar.TypeReg:
		x.Kind = n.File
		if !marker {
			o := f.Object{Key: key, Status: f.Live, Size: h.Size, Evidence: []f.Finding{{Check: "tar header", Result: "bounded", Reason: "header checksum and physical extent verified"}}}
			if checked {
				o.Evidence = append(o.Evidence, f.Finding{Check: "OCI DiffID", Result: "passed", Reason: "uncompressed SHA-256 matches supplied digest"})
			}
			if h.Size != 0 {
				o.Runs = []f.Run{{Span: f.Span{Length: h.Size}, State: f.Data, Member: m.ID, Physical: at}}
			}
			a.files[key] = o
		}
	case tar.TypeLink:
		target, err := clean(h.Linkname, false)
		if err != nil || strings.HasPrefix(path.Base(target), ".wh.") {
			return f.ErrCorrupt
		}
		x.Kind = n.File
		a.cost += len(target)
		a.links[p] = target
	case tar.TypeChar, tar.TypeBlock, tar.TypeSymlink, tar.TypeFifo:
		x.Kind = n.Special
	default:
		return f.ErrCorrupt
	}
	return a.add(x)
}

func (a *archive) complete(ctx context.Context) error {
	// A hard link can only name a regular object of this same changeset.
	// Resolve forward links too, without ever following host paths.
	for p := range a.links {
		if e := ctx.Err(); e != nil {
			return e
		}
		at := p
		seen := map[string]bool{}
		for {
			target, next := a.links[at]
			if !next {
				break
			}
			if seen[at] || len(seen) >= 128 {
				return f.ErrCorrupt
			}
			seen[at] = true
			at = target
		}
		obj := a.nodes[at]
		if _, ok := a.files[obj.Key]; !ok || obj.Kind != n.File {
			return f.ErrCorrupt
		}
		obj.Path = p
		a.nodes[p] = obj
	}
	// Archive parents may be implicit. They supply merge points, never data.
	var paths []string
	for p := range a.nodes {
		paths = append(paths, p)
	}
	for _, p := range paths {
		if e := ctx.Err(); e != nil {
			return e
		}
		for parent := path.Dir(p); parent != "."; parent = path.Dir(parent) {
			if x, ok := a.nodes[parent]; ok {
				if x.Kind != n.Directory {
					return f.ErrCorrupt
				}
				break
			}
			sum := sha256.Sum256([]byte(parent))
			dir := n.Node{Path: parent, Kind: n.Directory, Key: f.Key{Volume: a.volume, Object: "implicit-" + hex.EncodeToString(sum[:])}}
			if e := a.add(dir); e != nil {
				return e
			}
		}
	}
	return nil
}

// Inventory reads header positions, including file aliases, but leaves
// payload I/O to mapped reads unless an explicit DiffID is supplied.
func Inventory(ctx context.Context, m f.Member, id, diff string) (n.Layer, map[f.Key]f.Object, error) {
	if err := ctx.Err(); err != nil {
		return n.Layer{}, nil, err
	}
	if m.View == nil || m.Size < 2*record || m.Size%record != 0 {
		return n.Layer{}, nil, f.ErrCorrupt
	}
	digest := sha256.Sum256([]byte(m.ID + "\x00" + m.Version))
	vol := "tar-" + hex.EncodeToString(digest[:])
	if diff != "" {
		if err := verify(ctx, m, diff); err != nil {
			return n.Layer{}, nil, err
		}
		vol = diff
	}
	a := archive{volume: vol, nodes: map[string]n.Node{}, files: map[f.Key]f.Object{}, links: map[string]string{}}
	for at := int64(0); ; {
		if e := ctx.Err(); e != nil {
			return n.Layer{}, nil, e
		}
		h, data, e := header(ctx, m, at)
		if e != nil {
			return n.Layer{}, nil, e
		}
		if h == nil {
			break
		}
		size, e := align(h.Size)
		if e != nil || data > m.Size-size {
			return n.Layer{}, nil, f.ErrRange
		}
		if e = a.record(m, h, data, diff != ""); e != nil {
			return n.Layer{}, nil, e
		}
		at = data + size
	}
	if err := a.complete(ctx); err != nil {
		return n.Layer{}, nil, err
	}
	nodes := make([]n.Node, 0, len(a.nodes))
	for _, x := range a.nodes {
		nodes = append(nodes, x)
	}
	lay, err := n.OCI(ctx, id, nodes)
	if err != nil {
		return n.Layer{}, nil, err
	}
	return lay, a.files, nil
}
