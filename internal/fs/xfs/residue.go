package xfs

import (
	"bytes"
	"context"
	"fmt"
	"sort"
	"strconv"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

type methodSet uint16

const (
	standard methodSet = 1 << iota
	rawResidue
	estimatedResidue
	currentOnly
	journalOnly
	withoutLog
	released
	userAttributes
	linkTargets
	physicalInodes
	physicalSearch
	beforeTruncate
)

var _ f.MethodSelector = Driver{}

func (Driver) Methods() []string {
	return []string{"backup", "before-truncate", "current", "journal", "link-target", "no-log", "physical-inodes", "physical-search", "released", "residue", "residue-trim", "standard", "surviving-groups", "truncated", "user-xattr", "v4", "v4-free", "v4-owners", "v4-primary", "v4-released-names", "v4-secondary", "v4-truncated"}
}
func (Driver) SelectMethods(names []string) (f.Driver, error) {
	if len(names) == 1 && names[0] == "v4-released-names" {
		return v4ReleasedNames{cfg: Driver{methods: standard, backup: true, surviving: true, v4: true, v4Primary: true, v4Owners: true}}, nil
	}
	if len(names) == 1 && names[0] == "v4-secondary" {
		return survivingDriver{Driver{methods: standard, backup: true, surviving: true, v4: true, v4Secondary: true}}, nil
	}
	if len(names) == 1 && names[0] == "v4-free" {
		cfg := Driver{methods: standard, backup: true, surviving: true, v4: true, v4Primary: true, v4Owners: true}
		return v4FreeGuard{v4Inspector{Driver: cfg, cfg: cfg}}, nil
	}
	if len(names) == 1 && (names[0] == "v4" || names[0] == "v4-primary" || names[0] == "v4-owners") {
		return survivingDriver{Driver{methods: standard, backup: true, surviving: true, v4: true, v4Primary: names[0] != "v4", v4Owners: names[0] == "v4-owners"}}, nil
	}
	if len(names) == 1 && (names[0] == "truncated" || names[0] == "v4-truncated") {
		return truncatedDriver{Driver{methods: standard, backup: true, surviving: true, truncated: true, v4: names[0] == "v4-truncated"}}, nil
	}
	if len(names) == 1 && names[0] == "surviving-groups" {
		return survivingDriver{Driver{methods: standard, backup: true, surviving: true}}, nil
	}
	if len(names) == 1 && names[0] == "backup" {
		return Driver{methods: standard, backup: true}, nil
	}
	if len(names) == 1 {
		switch names[0] {
		case "before-truncate":
			return Driver{methods: beforeTruncate}, nil
		case "no-log":
			return Driver{methods: withoutLog}, nil
		case "link-target":
			return Driver{methods: linkTargets}, nil
		case "user-xattr":
			return Driver{methods: userAttributes}, nil
		case "current":
			return Driver{methods: currentOnly}, nil
		}
	}
	var m methodSet
	for _, name := range names {
		var add methodSet
		switch name {
		case "physical-search":
			add = physicalSearch
		case "physical-inodes":
			add = physicalInodes
		case "released":
			add = released
		case "journal":
			add = journalOnly
		case "standard":
			add = standard
		case "residue":
			add = rawResidue
		case "residue-trim":
			add = estimatedResidue
		default:
			return nil, f.ErrRange
		}
		if m&add != 0 {
			return nil, f.ErrRange
		}
		m |= add
	}
	if m&physicalSearch != 0 && m&^(physicalSearch|rawResidue|estimatedResidue) != 0 {
		return nil, f.ErrRange
	}
	if m == 0 || m&journalOnly != 0 && m&standard != 0 || m&rawResidue != 0 && m&estimatedResidue != 0 {
		return nil, f.ErrRange
	}
	return Driver{methods: m}, nil
}

// No length survives in this inode. Use only the old extent records
// themselves. Never interpret other fork types, missing ranges or later
// allocations as padding or new historical file data.
func (d *disk) staleExtents(in inode) ([]f.Run, bool) {
	// The RT bit is cleared on retirement. Without a proved earlier fork,
	// the same number could refer to two different members.
	if d.rtBlocks != 0 || in.mode != 0 || in.links != 0 || in.size != 0 || in.format != extents || in.count != 0 || in.birth == 0 || in.lsn == 0 || len(in.body) < 16 {
		return nil, false
	}
	body := bytes.TrimRight(in.body, "\x00")
	if len(body) == 0 {
		return nil, false
	}
	count := (len(body) + 15) / 16
	if count > len(in.body)/16 {
		return nil, false
	}
	var runs []f.Run
	var claims []f.Span
	var next int64
	for i := 0; i < count; i++ {
		e, err := d.extent(in.body[i*16:])
		if err != nil || e.unwritten || e.logical != next {
			return nil, false
		}
		next += e.length
		claims = append(claims, f.Span{Offset: e.physical, Length: e.length})
		col := d.groups[e.physical/d.agblocks]
		if !col.spaceOK || col.refUnknown || col.mapUnknown {
			return nil, false
		}
		start := e.physical % d.agblocks
		if end, ok := col.agreement(start, start+e.length); !ok || end != start+e.length {
			return nil, false
		}
		if end, ok := col.owners.free(start, start+e.length); !ok || end != start+e.length {
			return nil, false
		}
		if end, reserved := col.boundary(start, start+e.length); reserved || end != start+e.length {
			return nil, false
		}
		j := sort.Search(len(col.extents), func(j int) bool { return col.extents[j].end > start })
		if j == len(col.extents) || col.extents[j].first > start || col.extents[j].end < start+e.length {
			return nil, false
		}
		runs = append(runs, f.Run{Span: f.Span{Offset: e.logical * d.block, Length: e.length * d.block}, Member: d.m.ID, Physical: e.physical * d.block, State: f.Data})
	}
	sort.Slice(claims, func(i, j int) bool { return claims[i].Offset < claims[j].Offset })
	for i := 1; i < len(claims); i++ {
		if claims[i].Offset < claims[i-1].End() {
			return nil, false
		}
	}
	return runs, true
}

func (s *scanner) residue(ctx context.Context, in inode) (f.Object, bool, error) {
	var empty f.Object
	runs, ok := s.d.staleExtents(in)
	if !ok {
		return empty, false, nil
	}
	runs, excluded, e := s.usage.RestrictDeleted(ctx, s.d.m, logged(in), owner(in), runs)
	if e != nil || excluded != 0 {
		return empty, false, e
	}
	if s.searchClaims != nil {
		runs, excluded, e = s.searchClaims.RestrictDeleted(ctx, s.d.m, u.Stamp{Timeline: "xfs-physical"}, owner(in), runs)
		if e != nil || excluded != 0 {
			return empty, false, e
		}
	}
	key := f.Key{Volume: s.d.id, Object: strconv.FormatUint(in.number, 10), Snapshot: fmt.Sprintf("residue-%016x", in.lsn)}
	o, e := f.FragmentObject(key, runs, "free inode retains extent records, original owner and EOF not established")
	if e != nil {
		return empty, false, e
	}
	o.Evidence = append(o.Evidence, f.Finding{Check: "XFS inode residue", Result: "unverified", Reason: fmt.Sprintf("CRC32C and current free ranges checked, cleared inode %d generation %d, earlier ownership and reuse unknown", in.number, in.gen)})
	if s.methods&estimatedResidue != 0 {
		o, e = s.d.vol.EstimateTail(ctx, o, 1<<20)
		if e != nil {
			return empty, false, e
		}
		o.Key.Snapshot = "trim-" + key.Snapshot
	}
	return o, true, nil
}
