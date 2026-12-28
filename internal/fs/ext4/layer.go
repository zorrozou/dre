package ext4

import (
	"context"
	"fmt"
	"io/fs"
	"slices"
	"strconv"
	"strings"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	n "github.com/zorrozou/dre/pkg/namespace"
)

// An overlay must have a complete inventory. Tolerating a bad directory
// block as in the standalone recovery scan could expose a hidden lower file.
type row struct {
	name   string
	number uint32
	kind   byte
}

func (d *disk) active(ctx context.Context, id uint32) (inode, error) {
	if id < 2 || int64(id) > d.inodes || d.systemInode(id) {
		return inode{}, f.ErrCorrupt
	}
	rel := int64(id) - 1
	live, e := d.allocation(ctx, rel/d.ipg, rel%d.ipg, true)
	if e != nil {
		return inode{}, e
	}
	if !live {
		return inode{}, f.ErrCorrupt
	}
	v, e := d.inodeAt(ctx, int64(id))
	if e != nil {
		return inode{}, e
	}
	if v.links == 0 || v.dtime != 0 || v.flags&(encryptedFlag|eaInodeFlag) != 0 {
		return inode{}, f.ErrCorrupt
	}
	if v.kind != modeFile && v.kind != modeDir {
		return d.checkedInode(v)
	}
	return v, nil
}

func (d *disk) strictRows(ctx context.Context, v inode, parent uint32) ([]row, error) {
	if v.kind != modeDir || v.flags&(inlineFlag|0x1000) != 0 || v.size <= 0 || v.size%d.block != 0 || v.size > 64<<20 {
		return nil, fmt.Errorf("%w: unsupported layer directory", f.ErrCorrupt)
	}
	runs, e := d.mapping(ctx, v)
	if e != nil {
		return nil, e
	}
	var rows []row
	names := map[string]bool{}
	for _, r := range runs {
		if r.State != f.Data || r.Length%d.block != 0 {
			return nil, f.ErrGap
		}
		for off := int64(0); off < r.Length; off += d.block {
			if d.directoryBlocks != nil {
				if len(d.directoryBlocks) >= 1<<19 {
					return nil, f.ErrBudget
				}
				at := uint64((r.Physical + off) / d.block)
				if _, ok := d.directoryBlocks[at]; ok {
					return nil, f.ErrCorrupt
				}
				d.directoryBlocks[at] = dirLocation{dir: directory{num: v.num}, seed: v.seed}
			}
			p, err := d.read(ctx, r.Physical+off, d.block)
			if err != nil {
				return nil, err
			}
			tail := p[len(p)-12:]
			p = p[:len(p)-12]
			if u32(tail, 0) != 0 || u16(tail, 4) != 12 || tail[6] != 0 || tail[7] != 0xde || rawCRC(v.seed, p) != u32(tail, 8) {
				return nil, f.ErrCorrupt
			}
			for len(p) > 0 {
				id, rec, name, ok := d.entry(p)
				if !ok {
					return nil, f.ErrCorrupt
				}
				kind := p[7]
				p = p[rec:]
				if id == 0 {
					continue
				}
				if name == "" || !validName(name) || !f.ValidText(name, 255) || names[name] {
					return nil, f.ErrCorrupt
				}
				names[name] = true
				switch name {
				case ".":
					if id != v.num || kind != 2 {
						return nil, f.ErrCorrupt
					}
				case "..":
					if id != parent || kind != 2 {
						return nil, f.ErrCorrupt
					}
				default:
					if len(rows) >= 100000 {
						return nil, f.ErrBudget
					}
					rows = append(rows, row{name, id, kind})
				}
			}
		}
	}
	if !names["."] || !names[".."] {
		return nil, f.ErrCorrupt
	}
	return rows, nil
}

func layerType(v inode) (n.Kind, uint64, byte) {
	switch v.kind {
	case modeFile:
		return n.File, 0, 1
	case modeDir:
		return n.Directory, 0, 2
	case 0x2000:
		return n.Character, uint64(u32(v.bytes, 40)) | uint64(u32(v.bytes, 44))<<32, 3
	case 0x6000:
		return n.Special, 0, 4
	case 0x1000:
		return n.Special, 0, 5
	case 0xc000:
		return n.Special, 0, 6
	case 0xa000:
		return n.Special, 0, 7
	}
	return "", 0, 0
}

// Inventory reads a single checksummed, current ext4 subtree. It resolves
// no symlink and returns no partial list on error. The supplied member ID
// remains in every run so the merged namespace can use several images.
func Inventory(ctx context.Context, m f.Member, root string) ([]n.Node, map[f.Key]f.Object, error) {
	if !fs.ValidPath(root) || !f.ValidText(root, 4096) || strings.ContainsAny(root, "\\:") || strings.Count(root, "/") > 128 || m.View == nil {
		return nil, nil, f.ErrRange
	}
	g, p, e := geometryOf(ctx, m)
	if e != nil {
		return nil, nil, e
	}
	if !p.Matched || p.Unsupported != "" || !g.metadata || !g.filetype || g.orphanPresent {
		return nil, nil, fmt.Errorf("%w: layer requires ext4 metadata checksums", f.ErrCorrupt)
	}
	d, e := openDisk(ctx, m, p)
	if e != nil {
		return nil, nil, e
	}
	checks, e := d.reserveSystems(ctx)
	if e != nil {
		return nil, nil, e
	}
	d.directoryBlocks = make(map[uint64]dirLocation)
	dir, e := d.active(ctx, 2)
	if e != nil {
		return nil, nil, e
	}
	parent := uint32(2)
	visited := map[uint32]bool{}
	if root != "." {
		for _, part := range strings.Split(root, "/") {
			if visited[dir.num] {
				return nil, nil, f.ErrCorrupt
			}
			visited[dir.num] = true
			entries, e := d.strictRows(ctx, dir, parent)
			if e != nil {
				return nil, nil, e
			}
			i := slices.IndexFunc(entries, func(x row) bool { return x.name == part })
			if i < 0 || entries[i].kind != 2 {
				return nil, nil, f.ErrCorrupt
			}
			parent = dir.num
			dir, e = d.active(ctx, entries[i].number)
			if e != nil {
				return nil, nil, e
			}
		}
	}
	type work struct {
		row
		parent uint32
	}
	queue := []work{{row{".", dir.num, 2}, parent}}
	var nodes []n.Node
	files := map[f.Key]f.Object{}
	costs, runCount := 0, 0
	for i := 0; i < len(queue); i++ {
		if e := ctx.Err(); e != nil {
			return nil, nil, e
		}
		cur := queue[i]
		v, err := d.active(ctx, cur.number)
		if err != nil {
			return nil, nil, err
		}
		kind, dev, tag := layerType(v)
		if tag == 0 || cur.kind != tag {
			return nil, nil, f.ErrCorrupt
		}
		attrs, e := d.attributes(ctx, v)
		if e != nil {
			return nil, nil, e
		}
		costs += len(cur.name)
		for k, p := range attrs {
			costs += len(k) + len(p)
		}
		if costs > 64<<20 {
			return nil, nil, f.ErrBudget
		}
		key := f.Key{Volume: d.id, Object: strconv.FormatUint(uint64(v.num), 10), Generation: strconv.FormatUint(uint64(v.gen), 10)}
		nodes = append(nodes, n.Node{Path: cur.name, Kind: kind, Key: key, Size: v.size, Device: dev, Xattrs: attrs})
		switch kind {
		case n.Directory:
			if visited[v.num] {
				return nil, nil, f.ErrCorrupt
			}
			visited[v.num] = true
			rows, e := d.strictRows(ctx, v, cur.parent)
			if e != nil {
				return nil, nil, e
			}
			if len(rows) > 100000-len(queue) {
				return nil, nil, f.ErrBudget
			}
			for _, x := range rows {
				if cur.name != "." {
					x.name = cur.name + "/" + x.name
				}
				if len(x.name) > 4096 || strings.Count(x.name, "/") > 128 {
					return nil, nil, f.ErrBudget
				}
				queue = append(queue, work{x, v.num})
			}
		}
	}
	// A file may precede a nested directory in the traversal. Finish
	// recording the directory blocks before mapping the first payload.
	// Reread only the selected inodes, not their contents.
	for i, node := range nodes {
		if node.Kind != n.File {
			continue
		}
		key := node.Key
		if _, exists := files[key]; exists {
			continue
		}
		v, e := d.active(ctx, queue[i].number)
		if e != nil {
			return nil, nil, e
		}
		if v.kind != modeFile || v.size != node.Size || strconv.FormatUint(uint64(v.gen), 10) != key.Generation {
			return nil, nil, f.ErrCorrupt
		}
		runs, e := d.mapping(ctx, v)
		if e != nil {
			return nil, nil, e
		}
		runCount += len(runs)
		if runCount > 1<<19 {
			return nil, nil, f.ErrBudget
		}
		ev := []f.Finding{{Check: "layer inode", Result: "live", Reason: "allocated ext4 object with verified inode, directory and attribute metadata"}}
		files[key] = f.Object{Status: f.Live, Key: key, Size: v.size, Runs: runs, Evidence: append(ev, checks...)}
	}
	return nodes, files, nil
}
