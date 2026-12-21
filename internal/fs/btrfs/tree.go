package btrfs

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	b "github.com/zorrozou/dre/pkg/btree"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

const (
	header   = 101
	maxNodes = 8192
	maxItems = 262144
)

type key struct {
	object uint64
	typ    byte
	offset uint64
}

func parseKey(raw []byte) key { return key{u64(raw, 0), raw[8], u64(raw, 9)} }
func compare(a, z key) int {
	return cmp.Or(cmp.Compare(a.object, z.object), cmp.Compare(a.typ, z.typ), cmp.Compare(a.offset, z.offset))
}

type edge struct {
	address int64
	gen     uint64
	level   byte
	child   bool
	first   key
}
type item struct {
	raw      []byte
	member   string
	physical int64
}
type page = b.Page[key, edge, item]

func (d *disk) validHeader(p []byte, e edge, owner uint64) bool {
	if len(p) != int(d.node) || len(p) < header || !matches(d.sum, p[:32], p[32:]) || identifier(p, 32) != d.id || int64(u64(p, 48)) != e.address ||
		u64(p, 80) != e.gen || p[100] != e.level || u64(p, 56)&1 == 0 {
		return false
	}
	u := identifier(p, 64)
	if u == (uuid{}) || d.chunkUUID != (uuid{}) && u != d.chunkUUID {
		return false
	}
	// A snapshot can share whole subtrees with its source. Its own root
	// still has to identify the selected tree. The parent binds each child.
	actual := u64(p, 88)
	return actual == owner || e.child && fsTree(owner) && fsTree(actual)
}

func (d *disk) decode(p []byte, r f.Run, e edge) (page, error) {
	var out page
	size := 25
	if e.level > 0 {
		size = 33
	}
	n := int(u32(p, 96))
	if n < 0 || n > (len(p)-header)/size || n == 0 && (e.child || e.level > 0) {
		return out, bad
	}
	if d.items+int64(n) > maxItems {
		return out, f.ErrBudget
	}
	d.items += int64(n)
	end := len(p)
	for i := 0; i < n; i++ {
		j := header + i*size
		k := parseKey(p[j:])
		if i == 0 && e.child && e.first != k {
			return page{}, bad
		}
		out.Keys = append(out.Keys, k)
		if e.level > 0 {
			child := edge{address: int64(u64(p, j+17)), gen: u64(p, j+25), level: e.level - 1, child: true, first: k}
			if !validAddress(child.address, d.sector) || child.gen == 0 || child.gen > e.gen {
				return page{}, bad
			}
			out.Children = append(out.Children, child)
		} else {
			at := int64(header) + int64(u32(p, j+17))
			length := int64(u32(p, j+21))
			if at < int64(header+n*size) || at+length != int64(end) {
				return page{}, bad
			}
			out.Values = append(out.Values, item{raw: p[at:end:end], member: r.Member, physical: r.Physical + at})
			end = int(at)
		}
	}
	return out, nil
}

func (d *disk) page(ctx context.Context, owner uint64, e edge) (page, error) {
	if d.nodes >= maxNodes || d.bytes+d.node > 128<<20 {
		return page{}, f.ErrBudget
	}
	d.nodes++
	d.bytes += d.node
	if !validAddress(e.address, d.sector) || e.gen == 0 || e.gen > d.gen || e.level > maxLevel {
		return page{}, bad
	}
	kind := uint64(metadata)
	if owner == 3 {
		kind = system
	}
	runs, err := d.locations(ctx, f.Span{Offset: e.address, Length: d.node}, kind)
	if err != nil {
		return page{}, err
	}
	var valid []byte
	var source f.Run
	found := 0
	for _, r := range runs {
		p, ok, e2 := d.read(ctx, r)
		if e2 != nil {
			return page{}, e2
		}
		if !ok || !d.validHeader(p, e, owner) {
			continue
		}
		found++
		if valid == nil {
			valid, source = p, r
			continue
		}
		if !bytes.Equal(valid, p) {
			return page{}, fmt.Errorf("conflicting valid replicas at %d: %w", e.address, bad)
		}
	}
	if found == 0 {
		return page{}, fmt.Errorf("block %d of tree %d: %w", e.address, owner, b.ErrUnavailable)
	}
	if found < len(runs) {
		d.note("metadata-replica", "selected", fmt.Sprintf("tree %d block %d from %s byte %d, %d/%d valid", owner, e.address, source.Member, source.Physical, found, len(runs)))
	}
	d.chunkUUID = identifier(valid, 64)
	return d.decode(valid, source, e)
}

func (d *disk) walk(ctx context.Context, owner uint64, root edge, visit func(key, item) error) error {
	t := b.Tree[key, edge, item]{
		Root: root, Compare: compare, ID: func(e edge) uint64 { return uint64(e.address) },
		Limits: b.Limits{Depth: maxLevel + 1, Pages: maxNodes, Keys: maxItems},
		Read:   func(ctx context.Context, e edge) (page, error) { return d.page(ctx, owner, e) },
	}
	return t.Walk(ctx, b.Range[key]{Unbounded: true}, func(l b.Leaf[key, edge, item]) error {
		for i, k := range l.Keys {
			if i%128 == 0 && ctx.Err() != nil {
				return ctx.Err()
			}
			if e := visit(k, l.Values[i]); e != nil {
				return e
			}
		}
		return nil
	})
}
