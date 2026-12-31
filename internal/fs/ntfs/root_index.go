package ntfs

import (
	"context"
	"strings"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// This opt-in path recognizes the complete set on the tested NTFS 3.1
// volumes. System names are structural checks. None can become a hint.
var rootLabels = [...]string{
	"$MFT", "$MFTMirr", "$LogFile", "$Volume", "$AttrDef", ".",
	"$Bitmap", "$Boot", "$BadClus", "$Secure", "$UpCase", "$Extend",
}

type rootBindings [len(rootLabels)]struct{ id, parent ref }

func systemLabel(id ref, b []byte) (ref, bool) {
	if id.index >= uint64(len(rootLabels)) || id.seq == 0 ||
		len(b) < 68 || len(b) != 66+2*int(b[64]) || b[65] != 3 {
		return ref{}, false
	}
	parent := reference(u64(b, 0))
	if parent.index != 5 || parent.seq == 0 || id.index == 5 && id != parent {
		return ref{}, false
	}
	label, ok := text(b[66:])
	return parent, ok && label == rootLabels[id.index]
}

func reservedRootLabel(s string) bool {
	if s == ".." {
		return true
	}
	for _, name := range rootLabels {
		if strings.EqualFold(s, name) {
			return true
		}
	}
	return false
}

// Observe records already read during system exclusion. A conflicting
// second FILE_NAME is not resolved by guessing which one is current.
func (m *rootBindings) observe(r record) {
	if m == nil || r.number >= uint64(len(m)) || !r.live() || !r.unlisted() || r.base != 0 ||
		r.directory() != (r.number == 5 || r.number == 11) {
		return
	}
	var parent ref
	id := referenceFromRecord(&r)
	for _, a := range r.attrs {
		if a.kind != filename {
			continue
		}
		if parent.seq != 0 || a.name != "" || a.nonresident || a.flags != 0 {
			return
		}
		p, ok := systemLabel(id, a.bytes)
		if !ok {
			return
		}
		parent = p
	}
	if parent.seq != 0 {
		m[r.number].id = id
		m[r.number].parent = parent
	}
}

func (d *disk) confirmRoot(ctx context.Context, parent ref) error {
	if d.rootFiles == nil || parent.index != 5 || parent.seq == 0 {
		return f.ErrCorrupt
	}
	for i, item := range d.rootFiles {
		if item.id.seq == 0 || item.parent != parent || item.id.index != uint64(i) {
			return f.ErrCorrupt
		}
		used, err := d.records.bit(ctx, int64(i))
		if err != nil {
			return err
		}
		if !used {
			return f.ErrCorrupt
		}
	}
	return nil
}

type rootVisits uint16

func (v *rootVisits) add(m *rootBindings, id ref) bool {
	if m == nil || id.index >= uint64(len(m)) || id.seq == 0 || m[id.index].id != id {
		return false
	}
	bit := rootVisits(1) << id.index
	if *v&bit != 0 {
		return false
	}
	*v |= bit
	return true
}

func (v rootVisits) complete() bool { return v == (1<<len(rootLabels))-1 }

// Adding the last directory must not erase hints already obtained
// from other trees. Charge conservatively, including aliases.
func (idx *indexNames) fitsRoot(keys []directoryKey) bool {
	if idx.count+len(keys) > 65536 {
		return false
	}
	n := idx.bytes
	added := make(map[ref]int)
	for _, k := range keys {
		existing, has := idx.byID[k.id]
		if has && existing == nil || len(existing)+added[k.id] >= 128 {
			return false
		}
		added[k.id]++
		n += len(k.label.raw)
		if n > 8<<20 {
			return false
		}
	}
	return true
}
