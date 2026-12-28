package btrfs

import (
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

func (d *disk) headerRejection(p []byte, e edge, owner uint64) string {
	switch {
	case len(p) != int(d.node) || len(p) < header:
		return "incomplete tree page"
	case !matches(d.sum, p[:32], p[32:]):
		return "tree checksum mismatch"
	case identifier(p, 32) != d.id:
		return "wrong filesystem"
	case int64(u64(p, 48)) != e.address:
		return "wrong logical tree address"
	case u64(p, 80) != e.gen:
		return "wrong tree generation"
	case p[100] != e.level:
		return "wrong tree level"
	case u64(p, 56)&1 == 0:
		return "tree page not marked written"
	}
	u := identifier(p, 64)
	if u == (uuid{}) || d.chunkUUID != (uuid{}) && u != d.chunkUUID {
		return "wrong chunk tree identity"
	}
	// A snapshot can share whole subtrees with its source. Its own root
	// still has to identify the selected tree. The parent binds each child.
	actual := u64(p, 88)
	if actual != owner && !(e.child && fsTree(owner) && fsTree(actual)) {
		return "wrong tree owner"
	}
	return ""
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
	// A walk may stop before visiting every sibling when one child is
	// unavailable. Keep all child locations from this decoded node.
	for _, child := range out.Children {
		d.reservePage(child.address)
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
	d.reservePage(e.address)
	pick, err := d.vol.ReadReplicas(ctx, f.Span{Offset: e.address, Length: d.node}, runs, func(_ context.Context, _ f.Run, p []byte) (string, error) {
		return d.headerRejection(p, e, owner), nil
	})
	if err != nil {
		return page{}, err
	}
	if pick.Conflict || pick.Usable < len(runs) {
		result := "selected"
		why := fmt.Sprintf("tree %d block %d, %d/%d valid", owner, e.address, pick.Usable, len(runs))
		if pick.Conflict {
			result = "conflict"
		} else if pick.Usable == 0 {
			result = "unavailable"
		} else {
			why += fmt.Sprintf(", from %s byte %d", pick.Source.Member, pick.Source.Physical)
		}
		for i, proof := range pick.Proofs {
			if proof.Verdict == f.ReplicaChecked && !pick.Conflict {
				continue
			}
			place := proof.Source.Member
			if place != "" {
				place += fmt.Sprintf(" byte %d", proof.Source.Physical)
			}
			why += fmt.Sprintf(", copy %d", i+1)
			if place != "" {
				why += " " + place
			}
			why += " " + string(proof.Verdict)
			if proof.Reason != "" {
				why += " " + proof.Reason
			}
		}
		d.note("metadata-replica", result, why)
	}
	if pick.Conflict {
		return page{}, fmt.Errorf("conflicting valid replicas at %d: %w", e.address, bad)
	}
	if pick.Usable == 0 {
		return page{}, fmt.Errorf("block %d of tree %d: %w", e.address, owner, b.ErrUnavailable)
	}
	d.chunkUUID = identifier(pick.Bytes, 64)
	return d.decode(pick.Bytes, pick.Source, e)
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
