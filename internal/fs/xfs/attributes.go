package xfs

import (
	"bytes"
	"context"
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strconv"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Kept only on a current, CRC-checked V5 inode. Do not retain bytes
// from inode log items, tombstones, or another incarnation.
type attributeFork struct {
	start  int64
	format byte
	count  uint32
	raw    []byte
}
type userValue struct {
	name   string
	size   int64
	runs   []f.Run
	source string
}

// The namespace flag is outside the name. Keep the byte representation
// reversible, including a literal percent sign and invalid UTF-8.
func userStream(raw []byte) string { return "xattr.user." + url.PathEscape(string(raw)) }

type shortAttribute struct {
	name, value []byte
	flags       byte
	offset      int64
}

// Validate the complete short-form list before interpreting any namespace.
// The slices borrow the checked fork for this inode only.
func (d *disk) shortAttributes(a attributeFork) ([]shortAttribute, error) {
	b := a.raw
	if a.format != local || a.count != 0 || len(b) < 4 || a.start < 0 || a.start > d.m.Size-int64(len(b)) {
		return nil, f.ErrCorrupt
	}
	total, n := int(u16(b, 0)), int(b[2])
	if total < 4 || total > len(b) || b[3] != 0 {
		return nil, f.ErrCorrupt
	}
	b = b[:total]
	out := make([]shortAttribute, 0, n)
	j := 4
	for i := 0; i < n; i++ {
		if j+3 > total {
			return nil, f.ErrCorrupt
		}
		length, size, flags := int(b[j]), int(b[j+1]), b[j+2]
		j += 3
		if length == 0 || j+length+size > total || flags != 0 && flags != 2 && flags != 4 && flags != 8 {
			return nil, f.ErrCorrupt
		}
		key := b[j : j+length]
		if bytes.IndexByte(key, 0) >= 0 {
			return nil, f.ErrCorrupt
		}
		j += length
		out = append(out, shortAttribute{key, b[j : j+size], flags, a.start + int64(j)})
		j += size
	}
	if j != total {
		return nil, f.ErrCorrupt
	}
	return out, nil
}

// Non-user names and values are neither copied into objects nor exported.
func (d *disk) shortUser(a attributeFork) ([]userValue, error) {
	return d.shortValues(a, nil)
}

func (d *disk) shortValues(a attributeFork, parents parentSet) ([]userValue, error) {
	rows, err := d.shortAttributes(a)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	out := make([]userValue, 0, len(rows))
	for _, r := range rows {
		if r.flags == 8 && parents != nil {
			if err := parents.add(r.name, r.value); err != nil {
				return nil, err
			}
		}
		if r.flags != 0 {
			continue
		}
		name := userStream(r.name)
		if seen[name] {
			return nil, f.ErrCorrupt
		}
		seen[name] = true
		v := userValue{name: name, size: int64(len(r.value)), source: "V5 short-form attribute, checked inode CRC, namespace, entry count, lengths and name bytes"}
		if v.size != 0 {
			v.runs = []f.Run{{Span: f.Span{Length: v.size}, State: f.Data, Member: d.m.ID, Physical: r.offset}}
		}
		out = append(out, v)
	}
	return out, nil
}

// Check the allocated inode's physical home before reading separate
// streams for attributes or symbolic link targets.
func (d *disk) streamHome(n uint64) bool {
	pos, e := d.inodeOffset(n)
	if e != nil {
		return false
	}
	block := pos / d.block
	id, local := block/d.agblocks, block%d.agblocks
	g := &d.groups[id]
	if !g.filesOK || !g.spaceOK || g.mapUnknown || g.refUnknown || d.overlapsLog(block, 1) {
		return false
	}
	if free, e := g.unused(local); e != nil || free {
		return false
	}
	if _, system := g.boundary(local, local+1); !system {
		return false
	}
	if !d.rmap {
		return true
	}
	if g.owners == nil {
		return false
	}
	v := g.owners.inodes
	i := sort.Search(len(v), func(i int) bool { return v[i].end > local })
	return i < len(v) && v[i].first <= local
}

func (s *scanner) attributeValues(ctx context.Context, n uint64) ([]f.Object, error) {
	d := s.d
	if n == 0 || n == d.root || n == d.rbm || n == d.rsum || slices.Contains(d.quotas[:], n) {
		return nil, nil
	}
	if valid, free := d.slot(n); !valid || free {
		return nil, nil
	}
	in, e := d.inodeAt(ctx, n)
	if e != nil {
		return nil, e
	}
	if in.mode != regular || in.links == 0 || in.attr == nil {
		return nil, nil
	}
	if !d.streamHome(n) {
		return nil, f.ErrGap
	}
	a := *in.attr
	if in.format != extents && in.format != btree || in.format == extents && in.count > uint64(len(in.body)/16) {
		return nil, f.ErrCorrupt
	}
	if len(a.raw) == 0 {
		return nil, f.ErrCorrupt
	}
	if a.format == extents && a.count == 0 {
		return nil, nil
	}
	var values []userValue
	var parents parentSet
	if d.parents {
		parents = parentSet{}
	}
	switch a.format {
	case local:
		values, e = d.shortValues(a, parents)
	case extents, btree:
		values, e = d.leafAttributes(ctx, in, parents, true)
	default:
		return nil, f.ErrGap
	}
	if e != nil {
		return nil, e
	}
	var links []f.Link
	for _, link := range s.links[n] {
		if link.Visibility == f.Visible && link.Proven {
			links = append(links, link)
		}
	}
	var proof []f.Finding
	if d.parents {
		// Do not misinterpret a reflagged private record as user data.
		// A missing or malformed parent set compromises the namespace.
		if uint64(len(parents)) != uint64(in.links) {
			return nil, f.ErrCorrupt
		}
		common := f.Object{Links: links}
		s.applyParentLinks(in, &common, parents, true)
		proof = common.Evidence
	}
	objects := make([]f.Object, 0, len(values))
	for _, v := range values {
		k := f.Key{Volume: d.id, Object: strconv.FormatUint(n, 10), Generation: strconv.FormatUint(uint64(in.gen), 10), Stream: v.name}
		obj := f.Object{Key: k, Size: v.size, Status: f.Live, Links: links, Runs: v.runs, Evidence: []f.Finding{
			{Check: "XFS user attribute", Result: "corroborated", Reason: v.source},
			{Check: "XFS attribute home", Result: "corroborated", Reason: fmt.Sprintf("allocated regular inode %d generation %d, attribute fork starts at member byte %d", n, in.gen, a.start)},
		}}
		obj.Evidence = append(obj.Evidence, proof...)
		var missing int64
		for _, r := range v.runs {
			if r.State == f.Missing {
				missing += r.Length
			}
		}
		if missing > 0 {
			obj.Evidence = append(obj.Evidence, f.Finding{Check: "XFS remote attribute", Result: "incomplete", Reason: fmt.Sprintf("%d bytes withheld, missing or unverified value blocks", missing)})
		}
		objects = append(objects, obj)
	}
	return objects, nil
}

// A fresh Open can always resume by ordinal. Within this Open keep
// only the remaining descriptors of one already checked attribute
// fork. No payloads, reads or results survive into a new scanner.
type streamRemainder struct {
	cursor uint64
	items  []f.Object
}

// Reserve 16 bits for the next stream ordinal.
func (s *scanner) nextStreams(ctx context.Context, cursor uint64, limit int) (f.Batch, error) {
	var b f.Batch
	slots := uint64(len(s.chunks)) * 64
	slot, next := cursor>>16, int(cursor&0xffff)
	if slot > slots || slot == slots && next != 0 || limit < 1 {
		return b, f.ErrRange
	}
	if cursor == 0 {
		b.Issues = append(b.Issues, s.issues...)
	}
	pending := s.streams.Swap(nil)
	stop := min(slots, slot+4096)
	for slot < stop && len(b.Objects) < limit {
		if e := ctx.Err(); e != nil {
			return b, e
		}
		n := s.chunks[slot/64] + slot%64
		var list []f.Object
		var e error
		if pending != nil && next > 0 && pending.cursor == slot<<16|uint64(next) {
			list = pending.items
			pending = nil
		} else if s.methods == linkTargets {
			list, e = s.targetValues(ctx, n)
		} else {
			list, e = s.attributeValues(ctx, n)
			if next > 0 && next < len(list) {
				clear(list[:next])
			}
		}
		if e != nil {
			if !isolated(e) {
				return b, e
			}
			if len(b.Issues) < 128 {
				reason := "invalid or unavailable attribute fork"
				if e == f.ErrGap {
					reason = "attribute namespace or mapping not fully supported or unavailable"
				}
				if s.methods == linkTargets {
					reason = "invalid or unavailable symlink target"
				}
				b.Issues = append(b.Issues, issue(n, reason))
			}
		}
		if next != 0 && next >= len(list) {
			return b, f.ErrRange
		}
		if s.d.parents && next == 0 && len(list) > 0 && len(b.Issues) < 128 &&
			slices.ContainsFunc(list[0].Evidence, func(x f.Finding) bool { return x.Check == "XFS parent pointers" && x.Result == "incomplete" }) {
			b.Issues = append(b.Issues, issue(n, "some or all stream parent pointers unavailable or inconsistent, unconfirmed links remain hints"))
		}
		if len(list) > 0xffff {
			return b, f.ErrBudget
		}
		take := min(limit-len(b.Objects), len(list)-next)
		b.Objects = append(b.Objects, list[next:next+take]...)
		if next+take < len(list) {
			// Entries from one attribute fork share their link list. Keep
			// callers from modifying links in a future batch through this one.
			if s.methods == userAttributes {
				group := b.Objects[len(b.Objects)-take:]
				links := slices.Clone(group[0].Links)
				for j := range group {
					group[j].Links = links
				}
				clear(list[next : next+take])
				s.streams.Store(&streamRemainder{cursor: slot<<16 | uint64(next+take), items: list})
			}
			next += take
			break
		}
		slot++
		next = 0
	}
	b.Next = slot<<16 | uint64(next)
	b.Done = slot == slots
	return b, nil
}
