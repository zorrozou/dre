package btrfs

import (
	"context"
	"fmt"
	"math"
	"strings"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type root struct {
	edge
	dir        uint64
	id, parent uuid
	readonly   bool
}
type rootRef struct {
	dir, sequence uint64
	name          string
}

func fsTree(id uint64) bool { return id == 5 || id >= 256 && id <= math.MaxUint64-255 }
func nameOK(s string) bool {
	return f.ValidText(s, 255) && s != "" && s != "." && s != ".." && !strings.ContainsAny(s, "/\\:")
}
func (d *disk) rootRecord(v []byte) (root, error) {
	if len(v) < 239 {
		return root{}, bad
	}
	x := root{edge: edge{gen: u64(v, 160), address: int64(u64(v, 176)), level: v[238]}, dir: u64(v, 168), readonly: u64(v, 208)&1 != 0}
	if !validAddress(x.address, d.sector) || x.gen == 0 || x.gen > d.gen || x.level > maxLevel || u32(v, 216) == 0 {
		return root{}, bad
	}
	if len(v) >= 279 && u64(v, 239) == x.gen {
		x.id = identifier(v, 247)
		x.parent = identifier(v, 263)
	}
	return x, nil
}
func (d *disk) loadRoots(ctx context.Context) error {
	roots := map[uint64]root{}
	forward := map[[2]uint64]rootRef{}
	backward := map[[2]uint64]rootRef{}
	err := d.walk(ctx, 1, edge{address: d.root, gen: d.gen, level: d.level}, func(k key, x item) error {
		v := x.raw
		switch k.typ {
		case 132:
			if k.offset != 0 || k.object != 7 && !fsTree(k.object) {
				return nil
			}
			if len(roots) >= 4096 {
				return f.ErrBudget
			}
			r, e := d.rootRecord(v)
			if e != nil || k.object != 7 && r.dir != 256 {
				d.note("root-item", "withheld", fmt.Sprintf("invalid or inactive tree %d", k.object))
				return nil
			}
			roots[k.object] = r
		case 144, 156:
			if !fsTree(k.object) || !fsTree(k.offset) || k.object == k.offset || len(v) < 18 || int(u16(v, 16)) != len(v)-18 || !nameOK(string(v[18:])) {
				d.note("root-link", "withheld", "invalid subvolume reference")
				return nil
			}
			r := rootRef{dir: u64(v, 0), sequence: u64(v, 8), name: string(v[18:])}
			if k.typ == 156 {
				forward[[2]uint64{k.object, k.offset}] = r
			} else {
				backward[[2]uint64{k.offset, k.object}] = r
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("root tree: %w", err)
	}
	if _, ok := roots[5]; !ok {
		return fmt.Errorf("top-level filesystem tree: %w", bad)
	}
	d.roots = roots
	d.refs = map[[2]uint64]rootRef{}
	for k, v := range forward {
		if backward[k] == v && roots[k[0]].gen != 0 && roots[k[1]].gen != 0 {
			d.refs[k] = v
		}
	}
	if len(forward) != len(d.refs) || len(backward) != len(d.refs) {
		d.note("root-link", "withheld", "subvolume references missing or inconsistent")
	}
	return nil
}
func (d *disk) layout(ctx context.Context) error {
	if e := d.loadChunks(ctx); e != nil {
		return e
	}
	return d.loadRoots(ctx)
}
