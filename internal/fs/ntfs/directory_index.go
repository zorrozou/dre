package ntfs

import (
	"fmt"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// An invalid index size disables name hints, without invalidating the
// MFT. The backup-boot path still requires this field to be valid.
func indexUnit(encoded byte, cluster int64) int64 {
	size := int64(int8(encoded))
	if size < -16 || size == 0 {
		return 0
	}
	if size < 0 {
		size = 1 << uint(-size)
	} else {
		size *= cluster
	}
	if size < 512 || size > 65536 || size&(size-1) != 0 {
		return 0
	}
	return size
}

type directoryKey struct {
	id    ref
	label name
	at    int
	page  *uint64 // nil for an entry resident in the parent FILE record
}

// Keep resident hints available without reading an external page.
func (g geometry) smallIndex(dir record) ([]directoryKey, bool) {
	root, allocation, bitmap, ok := g.directoryAttributes(dir)
	if !ok || allocation.kind != 0 || bitmap.kind != 0 || u32(root.bytes, 28) != 0 {
		return nil, false
	}
	node, ok := indexEntries(root.bytes[16:], referenceFromRecord(&dir), root.valuePos+16, nil)
	return node.keys, ok
}

// Accept one self-contained FILE record. Attribute lists, alternate
// indexes and partial or conflicting layouts confer no authority.
func (g geometry) directoryAttributes(dir record) (root, allocation, bitmap attribute, ok bool) {
	if !dir.live() || !dir.directory() || dir.seq == 0 || dir.base != 0 ||
		dir.number < 24 && dir.number != 5 || !dir.unlisted() || extended(dir) ||
		g.indexSize == 0 || g.cluster <= 0 || g.sector <= 0 {
		return
	}
	for _, a := range dir.attrs {
		if a.name != "$I30" {
			continue
		}
		switch a.kind {
		case 0x90:
			if root.kind != 0 || a.nonresident || a.flags != 0 {
				return
			}
			root = a
		case 0xa0:
			if allocation.kind != 0 {
				return
			}
			allocation = a
		case bitmapAttr:
			if bitmap.kind != 0 {
				return
			}
			bitmap = a
		}
	}
	b := root.bytes
	if len(b) < 48 || len(b) > 65536 || u32(b, 0) != filename || u32(b, 4) != 1 ||
		int64(u32(b, 8)) != g.indexSize || b[12] == 0 || u32(b, 12) != uint32(b[12]) {
		return
	}
	unit := g.cluster
	if unit > g.indexSize {
		unit = g.sector
	}
	ok = int64(b[12])*unit == g.indexSize
	return
}

type directoryNode struct {
	system   []ref
	keys     []directoryKey
	children []uint64
}

// The first and used offsets are relative to the index header, not the
// page start. The last key of a branch is followed by one more child.
func indexEntries(h []byte, parent ref, base int, page *uint64) (directoryNode, bool) {
	var node directoryNode
	if len(h) < 32 || len(h) > 65536 || u32(h, 8) != uint32(len(h)) || u32(h, 12) > 1 {
		return node, false
	}
	first, used := int64(u32(h, 0)), int64(u32(h, 4))
	if first < 16 || first%8 != 0 || used < first+16 || used > int64(len(h)) || used%8 != 0 ||
		page == nil && (first != 16 || used != int64(len(h))) {
		return node, false
	}
	branch := int(u32(h, 12))
	seen := make(map[string]bool)
	for at := int(first); at+16 <= int(used); {
		e := h[at:used]
		length, key, flags := int(u16(e, 8)), int(u16(e, 10)), int(u16(e, 12))
		if u16(e, 14) != 0 || flags&^2 != branch || length > len(e) || length < 16+8*branch {
			return directoryNode{}, false
		}
		if branch != 0 {
			node.children = append(node.children, u64(e, length-8))
		}
		if flags&2 != 0 {
			if length != 16+8*branch || len(e) != length || key != 0 || u64(e, 0) != 0 {
				return directoryNode{}, false
			}
			return node, true
		}
		if key < 68 || length != ((16+key+7)&^7)+8*branch {
			return directoryNode{}, false
		}
		v := e[16 : 16+key]
		id := reference(u64(e, 0))
		if id.seq == 0 || key != 66+2*int(v[64]) {
			return directoryNode{}, false
		}
		// Only a root with external pages accepts the reserved self
		// reference. Keep the resident-only path unchanged.
		rootTree := parent.index == 5 && (page != nil || branch != 0)
		if rootTree && id.index < 24 {
			p, ok := systemLabel(id, v)
			if !ok || p != parent {
				return directoryNode{}, false
			}
			node.system = append(node.system, id)
			at += length
			continue
		}
		if id.index == parent.index {
			return directoryNode{}, false
		}
		label, ok := parseName(v)
		if !ok || label.parent != parent || seen[label.raw] {
			return directoryNode{}, false
		}
		if label, ok := text(v[66:]); !ok || rootTree && reservedRootLabel(label) {
			return directoryNode{}, false
		}
		seen[label.raw] = true
		if id.index >= 24 {
			node.keys = append(node.keys, directoryKey{id, label, base + at, page})
		}
		at += length
	}
	return directoryNode{}, false
}

type indexNames struct {
	byID         map[ref][]directoryKey
	count, bytes int
	limited      bool
	skipped      int
}

func (d *disk) collectNames(dir record) {
	idx := &d.index
	if idx.limited {
		return
	}
	keys, ok := d.smallIndex(dir)
	if !ok || len(keys) == 0 {
		return
	}
	for _, k := range keys {
		if k.id.index >= uint64(d.count) {
			return
		}
	}
	idx.remember(keys)
}

func (idx *indexNames) remember(keys []directoryKey) {
	if idx.limited {
		return
	}
	if idx.byID == nil {
		idx.byID = make(map[ref][]directoryKey)
	}
	for _, k := range keys {
		group, exists := idx.byID[k.id]
		if exists && group == nil {
			continue
		}
		if len(group) >= 128 {
			// Do not let ambiguous aliases hide independent objects.
			idx.byID[k.id] = nil
			idx.skipped++
			continue
		}
		if idx.count >= 65536 || idx.bytes+len(k.label.raw) > 8<<20 {
			// Never depend on a truncated prefix of an index.
			*idx = indexNames{limited: true}
			return
		}
		idx.byID[k.id] = append(group, k)
		idx.count++
		idx.bytes += len(k.label.raw)
	}
}

// A matching sequence is necessary, but by itself does not supersede
// the object's own name or confer any delivery authority.
func (d *disk) indexLinks(r record) []f.Link {
	keys, known := d.index.byID[referenceFromRecord(&r)]
	if !known {
		keys = d.pageNames.byID[referenceFromRecord(&r)]
	}
	if len(keys) == 0 {
		return nil
	}
	// A surviving parent reference on an otherwise damaged attribute
	// must not be silently replaced by another directory or sequence.
	parents := make(map[ref]bool)
	for _, a := range r.attrs {
		if a.kind != filename {
			continue
		}
		if a.nonresident || a.flags != 0 || len(a.bytes) < 8 {
			return nil
		}
		parents[reference(u64(a.bytes, 0))] = true
	}
	var out []f.Link
	for _, k := range keys {
		if len(parents) > 0 && !parents[k.label.parent] {
			continue
		}
		path, ok := d.path(k.label)
		if !ok || !path.Exact() || path.String() == "" {
			continue
		}
		p := k.label.parent
		why := fmt.Sprintf("resident $I30 entry at FILE offset %d, record references agree, no matching FILE_NAME on object, hint only", k.at)
		if k.page != nil {
			why = fmt.Sprintf("$I30 INDX at VCN %d, page offset %d, record references agree, no matching FILE_NAME on object, hint only", *k.page, k.at)
		}
		out = append(out, f.Named(f.Link{Parent: fmt.Sprintf("%d-%d", p.index, p.seq), Visibility: f.Unknown, Reason: why}, path))
	}
	return out
}
