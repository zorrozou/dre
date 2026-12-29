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
}

// Only a small $I30 index contained entirely inside the checked FILE
// record is eligible. No external pages or unallocated bytes are read.
func (g geometry) smallIndex(dir record) ([]directoryKey, bool) {
	if !dir.live() || !dir.directory() || dir.seq == 0 || dir.base != 0 ||
		dir.number < 24 && dir.number != 5 || !dir.unlisted() || extended(dir) ||
		g.indexSize == 0 || g.cluster <= 0 || g.sector <= 0 {
		return nil, false
	}
	var root attribute
	for _, a := range dir.attrs {
		if a.name != "$I30" {
			continue
		}
		switch a.kind {
		case 0x90:
			if root.kind != 0 || a.nonresident || a.flags != 0 {
				return nil, false
			}
			root = a
		case 0xa0, bitmapAttr:
			return nil, false
		}
	}
	b := root.bytes
	if len(b) < 48 || len(b) > 65536 || u32(b, 0) != filename || u32(b, 4) != 1 ||
		int64(u32(b, 8)) != g.indexSize || b[12] == 0 || u32(b, 12) != uint32(b[12]) {
		return nil, false
	}
	unit := g.cluster
	if unit > g.indexSize {
		unit = g.sector
	}
	if int64(b[12])*unit != g.indexSize {
		return nil, false
	}
	h := b[16:]
	if u32(h, 0) != 16 || u32(h, 4) != uint32(len(h)) || u32(h, 8) != uint32(len(h)) || u32(h, 12) != 0 {
		return nil, false
	}
	var entries []directoryKey
	seen := make(map[string]bool)
	for at := 16; at+16 <= len(h); {
		e := h[at:]
		length, key, flags := int(u16(e, 8)), int(u16(e, 10)), u16(e, 12)
		if u16(e, 14) != 0 {
			return nil, false
		}
		if flags == 2 {
			if length != 16 || len(e) != 16 || key != 0 || u64(e, 0) != 0 {
				return nil, false
			}
			return entries, true
		}
		if flags != 0 || length > len(e) || key < 68 || length != (16+key+7)&^7 {
			return nil, false
		}
		v := e[16 : 16+key]
		id := reference(u64(e, 0))
		if id.seq == 0 || id.index == dir.number || key != 66+2*int(v[64]) {
			return nil, false
		}
		label, ok := parseName(v)
		if !ok || label.parent != referenceFromRecord(&dir) || seen[label.raw] {
			return nil, false
		}
		if _, ok := text(v[66:]); !ok {
			return nil, false
		}
		seen[label.raw] = true
		if id.index >= 24 {
			entries = append(entries, directoryKey{id, label, root.valuePos + 16 + at})
		}
		at += length
	}
	// Reject the entire directory if the terminal entry is missing.
	return nil, false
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
	keys := d.index.byID[referenceFromRecord(&r)]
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
		out = append(out, f.Named(f.Link{Parent: fmt.Sprintf("%d-%d", p.index, p.seq), Visibility: f.Unknown, Reason: why}, path))
	}
	return out
}
