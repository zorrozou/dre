package xfs

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"sync/atomic"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

var _ f.Driver = Driver{}

type scanner struct {
	v4Owners      string
	parentEdges   map[uint64][]parentEdge
	streams       atomic.Pointer[streamRemainder]
	searchClaims  *u.Index
	physical      []uint64
	oldHomes      []int64
	splitChecked  bool
	splitSpace    *dataRelease
	released      []releaseRange
	rtUsage       *u.Index
	methods       methodSet
	usage         *u.Index
	d             *disk
	hist          map[uint64][]inode
	chunks        []uint64
	links         map[uint64][]f.Link
	issues        []f.Finding
	nameCost      int
	leafHints     map[uint64][]f.Link
	leafCost      int
	leafStopped   bool
	nodeStopped   bool
	nodeWork      int
	leafChanges   map[uint64]leafRetirement
	grown         map[uint64]leafOrigin
	growthCost    int
	growthStopped bool
	backup        string
}

func isolated(e error) bool {
	return errors.Is(e, f.ErrCorrupt) || errors.Is(e, f.ErrRange) || errors.Is(e, f.ErrGap)
}
func issue(n uint64, why string) f.Finding {
	return f.Finding{Check: "XFS metadata", Result: "incomplete", Reason: fmt.Sprintf("inode %d: %s", n, why)}
}
func (s *scanner) note(n uint64, why string) {
	if len(s.issues) < 96 {
		s.issues = append(s.issues, issue(n, why))
	}
}
func (d *disk) slot(n uint64) (bool, bool) {
	index := n >> (d.agbits + d.inobits)
	if index >= uint64(d.ags) {
		return false, false
	}
	a := d.groups[index]
	if !a.filesOK {
		return false, false
	}
	rel := uint32(n & ((1 << (d.agbits + d.inobits)) - 1))
	// A chunk contains 64 slots, but its first inode need not be a
	// multiple of 64. For example an AG may begin its first chunk at 96.
	i := sort.Search(len(a.inodes), func(i int) bool { return a.inodes[i].first > rel })
	if i == 0 {
		return false, false
	}
	row := a.inodes[i-1]
	offset := rel - row.first
	if offset >= 64 {
		return false, false
	}
	return row.holes&(1<<(offset/4)) == 0, row.free&(1<<offset) != 0
}
func (d *disk) allocated(n uint64) bool { valid, free := d.slot(n); return valid && !free }

func (cfg Driver) Open(ctx context.Context, v f.Volume, p f.Probe) (f.Scanner, error) {
	m, e := primary(v)
	if e != nil {
		return nil, e
	}
	g, actual, e := cfg.geometryFor(ctx, v, m)
	if e != nil {
		return nil, e
	}
	if !p.Matched || p.Unsupported != "" || actual != p {
		return nil, f.ErrCorrupt
	}
	return cfg.openChecked(ctx, v, m, g, p)
}
func (cfg Driver) openChecked(ctx context.Context, v f.Volume, m f.Member, g geometry, p f.Probe) (f.Scanner, error) {
	var e error
	d := &disk{geometry: g, m: m, vol: v, groups: make([]ag, g.ags)}
	if cfg.methods == 0 {
		cfg.methods = standard
	}
	d.streamMode = cfg.methods & (userAttributes | linkTargets)
	s := &scanner{d: d, links: make(map[uint64][]f.Link), methods: cfg.methods}
	if g.needsRepair {
		s.issues = append(s.issues, repairFinding())
	}
	if cfg.backup {
		s.backup = p.Reason
		d.secondary = true
		s.issues = append(s.issues, f.Finding{Check: "XFS secondary geometry", Result: "incomplete", Reason: s.backup})
	}
	if e = s.loadGroups(ctx, true); e != nil {
		return nil, e
	}
	if cfg.v4Owners {
		reason, err := d.checkV4Owners(ctx)
		if err != nil {
			if !isolated(err) {
				return nil, err
			}
			s.chunks = nil
			s.issues = append(s.issues, f.Finding{Check: "XFS V4 ownership", Result: "incomplete", Reason: reason})
			return s, nil
		}
		s.v4Owners = reason
	}
	if (cfg.methods&released != 0 || cfg.methods == beforeTruncate && d.rtBlocks == 0) && !d.v4 && !d.secondary && !d.external && d.block == 4096 && d.inodeSize == 512 && d.agblocks%8 == 0 &&
		(d.rtBlocks > 0 && d.rtUnit > 1 || d.rtBlocks == 0 && d.plainRelease) {
		d.releases = newReleaseIndex()
		if d.rtBlocks == 0 {
			d.releases.data = newDataRelease(d)
		}
	}
	if cfg.backup && !d.detached() && !d.v4 {
		if ready, err := s.confirmRoot(ctx); !ready {
			return s, err
		}
	}
	if d.rtBlocks != 0 {
		if e = d.openRT(ctx); e != nil {
			if !isolated(e) && !errors.Is(e, f.ErrBudget) {
				return nil, e
			}
			s.issues = append(s.issues, f.Finding{Check: "XFS realtime", Result: "incomplete", Reason: e.Error()})
		}
	}
	if cfg.methods == withoutLog {
		e = nil
		s.issues = append(s.issues, noLogFinding())
	} else {
		if cfg.methods&(physicalInodes|physicalSearch) != 0 {
			d.physMeta = &physicalReservations{}
		}
		s.hist, e = d.history(ctx)
		// An explicit log-dependent scan cannot silently finish when its log read exceeds the allowance.
		if (cfg.v4Owners || cfg.methods&(currentOnly|journalOnly|userAttributes|linkTargets|physicalInodes|physicalSearch|beforeTruncate) != 0) && errors.Is(e, f.ErrBudget) {
			return nil, e
		}
	}
	if e != nil {
		if !isolated(e) && !errors.Is(e, f.ErrBudget) {
			return nil, e
		}
		s.issues = append(s.issues, f.Finding{Check: "XFS historical log", Result: "incomplete", Reason: e.Error()})
	}
	if s.methods&physicalSearch != 0 && e != nil && !errors.Is(e, f.ErrGap) {
		s.chunks = nil
		s.issues = append(s.issues, f.Finding{Check: "XFS physical search", Result: "incomplete", Reason: "inconsistent log structure, withholding detached inodes"})
		return s, nil
	}
	if d.streamMode != 0 && (e != nil || !d.cleanEndpoint || d.logHead == 0 || d.parents && d.activeTail != 0 || d.external || d.secondary || d.v4 || d.rtBlocks != 0) {
		s.chunks = nil
		check := "XFS user attribute"
		if cfg.methods == linkTargets {
			check = "XFS symlink target"
		}
		s.issues = append(s.issues, f.Finding{Check: check, Result: "incomplete", Reason: "requires primary V5 with complete internal log and clean terminal unmount"})
		return s, nil
	}
	if cfg.methods == currentOnly && (e != nil || !d.cleanEndpoint || (d.exchange || d.parents) && (d.logHead == 0 || d.activeTail != 0)) {
		s.chunks = nil
		s.issues = append(s.issues, f.Finding{Check: "XFS current stage", Result: "incomplete", Reason: "current version requires a verified terminal unmount; no objects selected"})
		return s, nil
	}
	if cfg.backup && (e != nil || d.logHead == 0 || d.activeTail != 0) {
		s.chunks = nil
		s.issues = append(s.issues, f.Finding{Check: "XFS secondary log", Result: "incomplete", Reason: "no verified clean log endpoint, withholding all objects"})
		return s, nil
	}
	if d.v4 {
		d.v4History = s.hist
		if s.v4Owners != "" && !d.dirLimit {
			d.v4LastDir = make(map[int64]uint64)
			for page := range d.dirPages {
				d.v4LastDir[page.pos] = max(d.v4LastDir[page.pos], page.lsn)
			}
		}
		if !d.detached() {
			if ready, err := s.confirmRoot(ctx); !ready {
				return s, err
			}
		}
	}
	if d.activeTail != 0 {
		s.issues = append(s.issues, f.Finding{Check: "XFS log endpoint", Result: "incomplete", Reason: "committed external log without a final unmount, checking on-disk preimages without replay"})
	}
	if d.nodeLog.limited && len(d.nodePages) > 0 {
		s.note(0, "historical node write budget reached")
	}
	if d.nodeLimit {
		s.note(0, "historical node directory page budget reached")
	}
	if d.leafLimit {
		s.note(0, "historical leaf directory page budget reached")
	}
	if d.dirLimit {
		s.note(0, "historical directory page budget reached")
	}
	s.usage, e = s.claims(ctx)
	if e != nil {
		return nil, e
	}
	if d.rtSpace.spaceOK {
		s.rtUsage, e = s.claimsFor(ctx, d.rt, true)
		if e != nil {
			return nil, e
		}
	}
	if s.methods&physicalSearch != 0 {
		if err := s.searchPhysical(ctx); err != nil {
			return nil, err
		}
		return s, nil
	}
	if e = s.prepareReleased(ctx); e != nil {
		return nil, e
	}
	if s.methods == beforeTruncate {
		return s, nil // historical suffixes have no proven names
	}
	if s.methods&physicalInodes != 0 {
		if e = s.preparePhysical(ctx); e != nil {
			return nil, e
		}
	}
	if s.methods&^(released|physicalInodes) == 0 {
		s.chunks = nil
		return s, nil
	}
	if e = s.names(ctx); e != nil {
		return nil, e
	}
	return s, nil
}
func (s *scanner) confirmRoot(ctx context.Context) (bool, error) {
	d := s.d
	var in inode
	var err error
	if !d.allocated(d.root) {
		err = f.ErrGap
	} else {
		in, err = d.inodeAt(ctx, d.root)
	}
	if err == nil && (in.mode != directory || in.links == 0) {
		err = f.ErrCorrupt
	}
	if err == nil {
		_, err = d.dirEntries(ctx, in, d.root)
	}
	if err == nil {
		return true, nil
	}
	if !isolated(err) {
		return false, err
	}
	s.chunks = nil
	s.issues = append(s.issues, f.Finding{Check: "XFS secondary root", Result: "incomplete", Reason: "root namespace could not be checked, withholding all objects"})
	return false, nil
}

func (s *scanner) file(ctx context.Context, in inode, free, pending bool) (f.Object, error) {
	o := f.Object{Key: f.Key{Volume: s.d.id, Object: strconv.FormatUint(in.number, 10), Generation: strconv.FormatUint(uint64(in.gen), 10)}, Status: f.Live, Size: in.size}
	if free || pending {
		o.Key.Snapshot = fmt.Sprintf("xlog-%016x", in.lsn)
		o.Status = f.Deleted
	}
	for _, link := range s.links[in.number] {
		if free && link.Visibility == f.Deleted || !free && link.Visibility == f.Visible {
			if pending {
				link.Visibility = f.Deleted
				link.Proven = false
				link.Reason = "name in the allocated checkpoint before the committed XFS retirement"
			} else if s.methods == withoutLog {
				link.Proven = false
				link.Reason = "on-disk name only, XFS log inspection explicitly skipped"
			} else if !free && s.d.external && (s.d.activeTail != 0 || s.d.logHead == 0) {
				link.Proven = false
				link.Reason = "on-disk name only, external log not reconciled"
			}
			o.Links = append(o.Links, link)
		}
	}
	if free && !pending && s.methods != withoutLog {
		o.Links = s.appendLeafHints(o.Links, in.number)
	}
	o.Evidence = []f.Finding{{Check: "metadata CRC32C", Result: "passed", Reason: "v5 superblock, allocation group inode tree and on-disk inode"},
		{Check: "inode allocation", Result: o.Status, Reason: fmt.Sprintf("inode %d generation %d, birth stamp %016x, links %d", in.number, in.gen, in.birth, in.links)}}
	if s.methods == withoutLog {
		o.Evidence = append(o.Evidence, noLogFinding())
	}
	if s.d.v4 {
		o.Evidence[0] = f.Finding{Check: "XFS V4", Result: "corroborated", Reason: "no metadata CRC or on-disk LSN, checked two free trees, V2 core and flush counter against a CRC32C log chain"}
		o.Evidence[1].Reason = fmt.Sprintf("inode %d generation %d, links %d, no creation stamp", in.number, in.gen, in.links)
	}
	if s.v4Owners != "" {
		o.Evidence = append(o.Evidence, f.Finding{Check: "XFS V4 ownership", Result: "corroborated", Reason: s.v4Owners})
	}
	if s.backup != "" {
		o.Evidence = append(o.Evidence, f.Finding{Check: "XFS secondary geometry", Result: "corroborated", Reason: s.backup})
	}
	if s.d.detached() {
		o.Evidence = append(o.Evidence, f.Finding{Check: "XFS namespace", Result: "incomplete", Reason: "group zero unavailable, surviving names are relative hints only"})
	}
	if s.d.external {
		observation := f.Finding{Check: "external XFS log", Result: "unavailable", Reason: "on-disk allocation only, updates may be missing"}
		if m, ok := externalMember(s.d.vol); ok && s.d.logHead != 0 {
			observation.Result = "bound"
			observation.Reason = fmt.Sprintf("member %s, matching record UUID and header, terminal LSN %016x", m.ID, s.d.logHead)
		}
		o.Evidence = append(o.Evidence, observation)
	}
	if pending {
		o.Evidence[1].Result = "allocated"
		o.Evidence = append(o.Evidence, f.Finding{Check: "XFS log", Result: "pending retirement", Reason: fmt.Sprintf("on-disk LSN %016x and extent fork match the committed preimage, deletion %016x in active chain from %016x, no log replay", in.lsn, s.hist[in.number][0].lsn, s.d.activeTail)})
	}
	if free {
		if in.frames > 1 {
			o.Evidence = append(o.Evidence, f.Finding{Check: "XFS spanning transaction", Result: "corroborated", Reason: fmt.Sprintf("one committed transaction across %d checked records, first LSN %016x", in.frames, in.lsn)})
		}
		basis := "generation increment and same creation time"
		if s.d.v4 {
			basis = "V2 retirement, exact slot, generation increment and terminal core match"
		}
		o.Evidence = append(o.Evidence, f.Finding{Check: "XFS log", Result: "matched", Reason: fmt.Sprintf("LSN %016x, deletion record %016x, %s", in.lsn, s.hist[in.number][0].lsn, basis)}, f.Finding{Check: "historical ownership", Result: "unknown", Reason: "free space may have changed after deletion"})
	}
	if in.realtime {
		observation := f.Finding{Check: "XFS realtime", Result: "unavailable", Reason: "data member and realtime member are independent, no fallback"}
		if s.d.rtSpace.spaceOK {
			observation.Result = "supplied"
			observation.Reason = fmt.Sprintf("member %s, exact size, classic bitmap and summary agree (%s), supplied association has no independent device UUID or content check", s.d.rt.ID, s.d.rtOrder)
		}
		o.Evidence = append(o.Evidence, observation)
	}
	runs, e := s.d.mapping(ctx, in, free)
	if e != nil {
		return o, e
	}
	if (free || pending) && (!in.realtime || s.d.rtSpace.spaceOK) {
		ix, member := s.usage, s.d.m
		if in.realtime {
			ix, member = s.rtUsage, s.d.rt
		}
		var discarded int64
		runs, discarded, e = ix.RestrictDeleted(ctx, member, logged(in), owner(in), runs)
		if e != nil {
			return o, e
		}
		if discarded != 0 {
			o.Evidence = append(o.Evidence, f.Finding{Check: "post-deletion reuse", Result: "conflict", Reason: fmt.Sprintf("%d bytes withheld due to a later claim by a different XFS object", discarded)})
		}
	}
	if s.d.parents {
		if s.methods != currentOnly || free || pending || !s.d.cleanEndpoint || s.d.activeTail != 0 || s.d.logHead == 0 {
			return f.Object{}, f.ErrCorrupt
		}
		if err := s.confirmParentLinks(ctx, in, &o); err != nil {
			return f.Object{}, err
		}
	}
	if s.d.exchange {
		if s.methods != currentOnly || free || pending || !s.d.cleanEndpoint || s.d.activeTail != 0 || s.d.logHead == 0 {
			return o, f.ErrCorrupt
		}
		o.Evidence = append(o.Evidence, f.Finding{Check: "XFS range exchange", Result: "current", Reason: "exchange feature present, clean internal log endpoint; current mapping only, exchange history unknown"})
	}
	if note, ok := s.d.ownerFinding(in, free, runs); ok {
		o.Evidence = append(o.Evidence, note)
	}
	o.Runs = runs
	if s.d.needsRepair {
		if s.d.secondary || !s.methods.permitsRepairHints() {
			return f.Object{}, f.ErrCorrupt
		}
		markRepair(&o)
	}
	return o, nil
}

// The cursor is a slot in the sorted inode chunks, including sparse holes.
// A damaged group's inode tree is excluded as a whole and reported.
func (s *scanner) Next(ctx context.Context, cursor uint64, limit int) (f.Batch, error) {
	if s.methods == userAttributes || s.methods == linkTargets {
		return s.nextStreams(ctx, cursor, limit)
	}
	var b f.Batch
	ordinary := uint64(len(s.chunks)) * 64
	physicalStart := ordinary + uint64(len(s.released))
	total := physicalStart + uint64(len(s.physical))
	if cursor > total || limit < 1 {
		return b, f.ErrRange
	}
	if cursor == 0 {
		b.Issues = append(b.Issues, s.issues...)
	}
	d := s.d
	stop := min(cursor+4096, total)
	note := func(n uint64, why string) {
		if len(b.Issues) < 128 {
			b.Issues = append(b.Issues, issue(n, why))
		}
	}
	for cursor < stop && len(b.Objects) < limit {
		if e := ctx.Err(); e != nil {
			return b, e
		}
		if cursor >= physicalStart {
			n := s.physical[cursor-physicalStart]
			cursor++
			o, ok, e := s.physicalObject(ctx, n)
			if e != nil {
				if !isolated(e) {
					return b, e
				}
				note(n, "unavailable or inconsistent historical inode at its former physical address")
			} else if ok {
				b.Objects = append(b.Objects, o)
			}
			continue
		}
		if cursor >= ordinary {
			entry := s.released[cursor-ordinary]
			cursor++
			o, ok, e := s.releasedObject(ctx, entry)
			if e != nil {
				if !isolated(e) {
					return b, e
				}
				note(entry.number, e.Error())
				continue
			}
			if ok {
				b.Objects = append(b.Objects, o)
			}
			continue
		}
		n := s.chunks[cursor/64] + cursor%64
		cursor++
		if n == 0 || n == d.root || n == d.rbm || n == d.rsum || slices.Contains(d.quotas[:], n) {
			continue
		}
		valid, free := d.slot(n)
		stale := free && len(s.hist[n]) == 0
		if s.methods == beforeTruncate && (free || len(s.hist[n]) < 2) {
			continue
		}
		if !valid || !s.methods.examineSlot(free, stale, d.activeTail != 0) {
			continue
		}
		in, e := d.inodeAt(ctx, n)
		if e != nil {
			if !isolated(e) {
				return b, e
			}
			note(n, e.Error())
			continue
		}
		if s.methods == beforeTruncate {
			o, ok, err := s.truncateObject(ctx, in, s.hist[n])
			if err != nil {
				if !isolated(err) {
					return b, err
				}
				note(n, "cannot corroborate a prior version and release after truncation")
			} else if ok {
				b.Objects = append(b.Objects, o)
			}
			continue
		}
		if stale {
			o, ok, err := s.residue(ctx, in)
			if err != nil {
				if !isolated(err) {
					return b, err
				}
				note(n, err.Error())
				continue
			}
			if ok {
				b.Objects = append(b.Objects, o)
			}
			continue
		}
		var transition *f.Finding
		if free {
			old, ok := previous(in, s.hist[n])
			// The general predecessor may still report a positive
			// link count in the very commit that removed its last
			// name. Do not bypass sparse-file checks in that case.
			if ok && d.canCheckRetirement() && old.links > 0 && old.count > 0 &&
				old.size > 0 && old.forkBlocks < uint64((old.size-1)/d.block+1) {
				conflict, err := s.sparseNameGone(ctx, old.number, old.lsn, false)
				if err != nil {
					return b, err
				}
				if conflict {
					note(n, "sole recorded name removed in a sparse checkpoint still reporting links")
					continue
				}
			}
			if ok && s.ambiguousFinalCore(s.hist[n], s.links[n]) {
				note(n, "last recorded name disappeared while an unmapped core still reported one link")
				continue
			}
			if !ok {
				old, transition, e = s.splitUnlink(ctx, in, s.hist[n])
				if e == nil && transition == nil {
					old, transition, e = s.aliasUnlink(ctx, in, s.hist[n])
				}
				if e == nil && transition == nil {
					old, transition, e = d.beforeRelease(ctx, in, s.hist[n])
				}
				if e == nil && transition == nil {
					old, transition, e = s.sharedRetirement(ctx, in, s.hist[n])
				}
				if e == nil && transition == nil {
					old, transition, e = s.retiredAliases(ctx, in, s.hist[n])
				}
				if e == nil && transition == nil {
					old, transition, e = s.sparseRetirement(ctx, in, s.hist[n])
				}
				if e != nil {
					return b, e
				}
				ok = transition != nil
			}
			if !ok {
				if len(s.hist[n]) > 1 && s.hist[n][1].mode == regular {
					note(n, "unproven historical incarnation or unsupported fork")
				}
				continue
			}
			in = old
		} else {
			if in.mode != regular {
				continue
			}
			if in.links == 0 {
				note(n, "active inode has no links")
				continue
			}
		}
		pending := false
		if !free && d.activeTail != 0 {
			versions := s.hist[n]
			if len(versions) > 0 && versions[0].lsn >= d.activeTail && versions[0].lsn > in.lsn {
				if !pendingRetirement(in, versions, d.activeTail) {
					note(n, "active log differs from the on-disk inode without a matching committed preimage")
					continue
				}
				pending = true
			}
		}
		if !s.methods.acceptVersion(free, pending) {
			continue
		}
		o, e := s.file(ctx, in, free, pending)
		if e != nil {
			if !isolated(e) {
				return b, e
			}
			note(n, e.Error())
			continue
		}
		if transition != nil {
			o.Evidence = append(o.Evidence, *transition)
		}
		if s.backup != "" && o.Status == f.Live && !slices.ContainsFunc(o.Links, func(l f.Link) bool { return (l.Proven || d.detached()) && l.Visibility == f.Visible }) {
			// Historical secondary copies may omit internal inode numbers.
			note(n, "unnamed live inode on secondary geometry withheld")
			continue
		}
		if d.parents && (uint64(len(o.Links)) != uint64(in.links) || slices.ContainsFunc(o.Links, func(l f.Link) bool { return !l.Proven })) {
			note(n, "some or all parent pointers unavailable or inconsistent, unconfirmed links remain hints")
		}
		b.Objects = append(b.Objects, o)
	}
	b.Next = cursor
	b.Done = cursor == total
	return b, nil
}

func (Driver) Features() f.Features { return f.Features{Live: true, Deleted: true} }

func (s *scanner) loadGroups(ctx context.Context, chunks bool) error {
	d := s.d
	total := 0
	for i := int64(0); i < d.ags; i++ {
		if d.remaining != nil && !d.remaining[i] {
			if i != 0 && len(s.issues) < 96 {
				s.issues = append(s.issues, f.Finding{Check: "XFS secondary group", Result: "incomplete", Reason: fmt.Sprintf("group %d lacks matching superblock, AGF or AGI", i)})
			}
			continue
		}
		for _, space := range []bool{true, false} {
			if e := d.tree(ctx, i, space); e != nil {
				if !isolated(e) {
					return e
				}
				if len(s.issues) < 96 {
					s.issues = append(s.issues, f.Finding{Check: "XFS allocation tree", Result: "incomplete", Reason: fmt.Sprintf("group %d, free space %v: %v", i, space, e)})
				}
			}
		}
		if e := d.protect(ctx, i); e != nil {
			if !isolated(e) {
				return e
			}
			d.groups[i].spaceOK = false
			if len(s.issues) < 96 {
				s.issues = append(s.issues, f.Finding{Check: "XFS metadata reservations", Result: "incomplete", Reason: fmt.Sprintf("group %d invalid or unavailable freelist, allocation unknown", i)})
			}
		}
		if (d.groups[i].refUnknown || d.groups[i].refConflict) && len(s.issues) < 96 {
			why := "reference count tree unavailable, free blocks cannot be confirmed"
			if d.groups[i].refConflict {
				why = "reference count tree conflicts with free space, affected ranges withheld"
			}
			s.issues = append(s.issues, f.Finding{Check: "XFS reference counts", Result: "incomplete", Reason: fmt.Sprintf("group %d: %s", i, why)})
		}
		if (d.groups[i].mapUnknown || d.groups[i].mapConflict) && len(s.issues) < 96 {
			reason := "reverse mapping tree unavailable, no free blocks confirmed, live files rely on inode and allocation checks"
			if d.groups[i].mapConflict {
				reason = "reverse mappings overlap free space, conflicting ranges withheld"
			}
			s.issues = append(s.issues, f.Finding{Check: "XFS reverse mapping", Result: "incomplete", Reason: fmt.Sprintf("group %d: %s", i, reason)})
		}
		if n := len(d.groups[i].mismatches); n > 0 && len(s.issues) < 96 {
			s.issues = append(s.issues, f.Finding{Check: "XFS sharing agreement", Result: "conflict", Reason: fmt.Sprintf("group %d has %d ranges with contradictory reverse mappings and reference counts, affected blocks withheld", i, n)})
		}
		if d.remaining != nil && (!d.groups[i].spaceOK || !d.groups[i].filesOK) {
			d.groups[i] = ag{}
			continue
		}
		a := d.groups[i]
		total += len(a.extents) + len(a.inodes) + len(a.system) + a.owners.cost() + len(a.mismatches) + len(a.shared)
		if total > 1<<22 {
			return f.ErrBudget
		}
		if chunks && a.filesOK {
			for _, ch := range a.inodes {
				s.chunks = append(s.chunks, uint64(i)<<(d.agbits+d.inobits)|uint64(ch.first))
			}
		}
	}
	return nil
}
