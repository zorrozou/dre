package ext4

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

var _ f.Driver = Driver{}

func (cfg Driver) Open(ctx context.Context, v f.Volume, p f.Probe) (f.Scanner, error) {
	if cfg.replay {
		return cfg.openReplay(ctx, v, p)
	}
	return cfg.open(ctx, v, p, 0)
}
func (cfg Driver) open(ctx context.Context, v f.Volume, p f.Probe, at int64) (f.Scanner, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	m, e := dataMember(v)
	if e != nil {
		return nil, e
	}
	if cfg.backup && len(v.Members()) != 1 {
		return nil, f.ErrRange
	}
	d, e := cfg.readDisk(ctx, m, p, at)
	if cfg.backup && errors.Is(e, f.ErrGap) {
		return &scanner{d: &disk{}, withhold: true, issues: []f.Finding{{Check: "ext4 secondary evidence", Result: "incomplete", Reason: "current descriptor table unavailable"}}}, nil
	}
	if e != nil {
		return nil, e
	}
	if cfg.methods == 0 {
		cfg.methods = defaultMethods
	}
	s := &scanner{scanAllocated: cfg.scanAllocated, leafEvidence: cfg.leafEvidence, methods: cfg.methods, d: d, vol: v, directories: make(map[uint64]dirLocation), links: make(map[uint32][]f.Link)}
	if cfg.backup {
		s.backup = p.Reason
		s.issues = append(s.issues, f.Finding{Check: "ext4 backup geometry", Result: "incomplete", Reason: p.Reason})
		if cfg.recoverGDT {
			proof, why, err := s.recoverTables(ctx)
			if err != nil {
				return nil, err
			}
			if why != "" {
				s.withhold = true
				s.issues = append(s.issues, f.Finding{Check: "ext4 group table recovery", Result: "incomplete", Reason: why})
				return s, nil
			}
			s.descriptorEvidence = proof
			s.issues = append(s.issues, f.Finding{Check: "ext4 group table recovery", Result: "corroborated", Reason: proof})
		}
		why, err := s.secondaryReady(ctx)
		if err != nil {
			return nil, err
		}
		if why != "" {
			s.withhold = true
			s.issues = append(s.issues, f.Finding{Check: "ext4 secondary evidence", Result: "incomplete", Reason: why})
			return s, nil
		}
	}
	issues, e := d.reserveSystems(ctx)
	if e != nil {
		return nil, e
	}
	s.issues = append(s.issues, issues...)
	if cfg.target != nil {
		return s.openExpected(ctx, *cfg.target)
	}
	_, attached := journalMember(v)
	// Only ordinary internal journal recovery may retain a checked
	// suffix. Avoid mixing this evidence into detached or replay plans.
	s.retainedJournal = !attached && !cfg.backup && !cfg.replay && !cfg.replayed &&
		!cfg.leafEvidence && !cfg.scanAllocated && d.journalInode != 0 && d.journalUUID == ([16]byte{}) &&
		cfg.methods&journalMethod != 0 && cfg.methods&aggressiveMethod == 0
	if (attached || d.journalUUID != ([16]byte{})) && cfg.methods&(journalMethod|aggressiveMethod) != 0 {
		h, e := s.journal(ctx)
		if e != nil {
			if !isolated(e) {
				return nil, e
			}
			h = &history{problem: "external journal metadata unavailable"}
			s.history = h
		}
		if h.problem != "" {
			s.issues = append(s.issues, f.Finding{Check: "external journal", Result: "unavailable", Reason: h.problem})
		}
	}
	if e = s.names(ctx); e != nil {
		return nil, e
	}
	// Current extents and journal evidence may also describe allocated,
	// unlinked files. All methods require the same ownership checks.
	if e = s.prepareOrphans(ctx); e != nil {
		return nil, e
	}
	return s, nil
}

func (s *scanner) file(ctx context.Context, in inode, active bool) (f.Object, error) {
	var o f.Object
	origin, orphan := s.orphans[in.num]
	if orphan {
		if !active || in.links != 0 {
			return o, f.ErrCorrupt
		}
		o.Status = f.Deleted
	} else if active {
		if in.links == 0 || in.dtime != 0 {
			return o, f.ErrCorrupt
		}
		o.Status = f.Live
	} else {
		if in.links != 0 || in.dtime == 0 {
			return o, f.ErrCorrupt
		}
		o.Status = f.Deleted
		in.deleted = true
	}
	o.Size = in.size
	o.Key = f.Key{Volume: s.d.id, Object: strconv.FormatUint(uint64(in.num), 10), Generation: strconv.FormatUint(uint64(in.gen), 10)}
	for _, link := range s.links[in.num] {
		if o.Status == f.Live && link.Visibility == f.Visible || o.Status == f.Deleted && link.Visibility == f.Deleted {
			o.Links = append(o.Links, link)
		}
	}
	reason := fmt.Sprintf("inode %d at member offset %d, links %d, deletion time %d", in.num, in.loc, in.links, in.dtime)
	if orphan {
		reason = fmt.Sprintf("inode %d at member offset %d, still allocated, zero links", in.num, in.loc)
	}
	o.Evidence = []f.Finding{{Check: "inode allocation", Result: o.Status, Reason: reason}}
	if s.d.metadata {
		o.Evidence = append(o.Evidence, f.Finding{Check: "metadata CRC32C", Result: "passed", Reason: "superblock, group descriptor, inode bitmap and inode"})
	} else if s.d.legacyGDT {
		o.Evidence = append(o.Evidence, f.Finding{Check: "group descriptor CRC16", Result: "passed", Reason: "inode group descriptor only, no metadata_csum protection for superblock, inode or bitmaps"})
	}
	if in.deleted {
		o.Evidence = append(o.Evidence, f.Finding{Check: "historical ownership", Result: "unknown", Reason: "free blocks can have been modified after deletion"})
	}
	if orphan {
		o.Evidence = append(o.Evidence, f.Finding{Check: "orphan", Result: "listed", Reason: origin.reason})
		if origin.conflict != "" {
			o.Unresolved = origin.conflict
			o.Evidence = append(o.Evidence, f.Finding{Check: "allocation ownership", Result: "conflict", Reason: origin.conflict})
		}
	}
	if orphan && s.methods&orphanMethod == 0 {
		if in.size == 0 {
			// A logged empty lifetime can still be proven when the link
			// has disappeared but the inode has not yet been freed.
			prior := o
			restored, e := s.restore(ctx, in, &prior)
			if e != nil {
				return o, e
			}
			if restored && prior.Size == 0 {
				return prior, nil
			}
			o.Unresolved = "no proven empty lifetime in retained commits"
		} else {
			o.Evidence = append(o.Evidence, f.Finding{Check: "normal", Result: "examined", Reason: "current unlinked extent mapping with confirmed orphan membership"})
		}
	}
	if in.deleted && s.methods&journalMethod != 0 && (in.size == 0 || s.methods&currentMethod == 0) {
		if restored, e := s.restore(ctx, in, &o); e != nil {
			return o, e
		} else if restored {
			return o, nil
		}
	}
	if in.deleted && s.methods&currentMethod == 0 && !s.retainedExtent(in) {
		o.Unresolved = "no matching committed inode version"
		if in.size > 0 {
			o.Runs = []f.Run{{Span: f.Span{Length: in.size}, State: f.Missing, Reason: o.Unresolved}}
		}
		return o, nil
	}
	if in.deleted && in.size == 0 {
		o.Unresolved = "zero-length deletion record does not establish the original size"
		o.Evidence = append(o.Evidence, f.Finding{Check: "original length", Result: "unknown", Reason: "deleted inode length is zero and may have been truncated"})
	}
	if in.deleted {
		method := "normal"
		if s.methods&currentMethod == 0 {
			method = "aggressive"
		}
		o.Evidence = append(o.Evidence, f.Finding{Check: method, Result: "examined", Reason: "current unallocated inode"})
	}
	runs, e := s.d.mapping(ctx, in)
	if e != nil {
		return o, e
	}
	o.Runs = runs
	return o, nil
}

// Next consumes the table in small contiguous reads. The cursor counts inode
// slots already examined, followed by volume blocks for the optional leaf pass.
func (s *scanner) Next(ctx context.Context, cursor uint64, limit int) (f.Batch, error) {
	var batch f.Batch
	d := s.d
	if cursor >= uint64(d.inodes) && s.methods&aggressiveMethod != 0 {
		return s.leaves(ctx, cursor-uint64(d.inodes), limit)
	}
	if cursor > uint64(d.inodes) || limit < 1 {
		return batch, f.ErrRange
	}
	if cursor == 0 {
		batch.Issues = append(batch.Issues, s.issues...)
	}
	if s.withhold {
		batch.Done = true
		batch.Next = cursor
		return batch, nil
	}
	issue := func(n int64, why string) {
		if len(batch.Issues) < 128 {
			batch.Issues = append(batch.Issues, note(uint32(n), why))
		}
	}
	pos := max(int64(cursor), d.firstInode-1)
	stop := min(d.inodes, pos+4096)
	for pos < stop && len(batch.Objects) < limit {
		if e := ctx.Err(); e != nil {
			return batch, e
		}
		g := pos / d.ipg
		grp := d.groupsData[g]
		end := min(stop, (g+1)*d.ipg, pos+(1<<20)/d.inodeSize)
		if grp.invalid || grp.flags&1 != 0 {
			if grp.invalid {
				issue(pos+1, "invalid group descriptor")
			}
			pos = end
			continue
		}
		off := grp.table*d.block + pos%d.ipg*d.inodeSize
		data, e := d.read(ctx, off, (end-pos)*d.inodeSize)
		if e != nil {
			if !isolated(e) {
				return batch, e
			}
			// Retry at inode granularity. One bad sector must not suppress the table.
			data = nil
		}
		begin := pos
		for pos < end && len(batch.Objects) < limit {
			n := pos + 1
			delta := (pos - begin) * d.inodeSize
			pos++
			if slices.Contains(d.reserved, uint32(n)) {
				continue
			}
			var b []byte
			if data != nil {
				b = data[delta : delta+d.inodeSize]
			} else {
				b, e = d.read(ctx, off+delta, d.inodeSize)
				if e != nil {
					if !isolated(e) {
						return batch, e
					}
					issue(n, "unreadable inode")
					continue
				}
			}
			if u16(b, 0)&0xf000 != modeFile || u32(b, 32)&eaInodeFlag != 0 {
				continue
			}
			in, e := d.decodeInode(n, off+delta, b)
			if e != nil {
				issue(n, e.Error())
				continue
			}
			used, e := d.allocation(ctx, g, (n-1)%d.ipg, true)
			if e != nil {
				if !isolated(e) {
					return batch, e
				}
				issue(n, "unknown inode allocation")
				continue
			}
			if !used && s.methods&(currentMethod|journalMethod) == 0 && !s.retainedExtent(in) {
				continue
			}
			if used && in.links == 0 {
				// The orphan method covers all validated list entries.
				// Normal only covers retained nonempty extents, while
				// journal alone can separately prove a zero-length version.
				if s.methods&orphanMethod == 0 && !(s.methods&currentMethod != 0 && in.size > 0 && in.flags&extentFlag != 0) && !(s.methods&journalMethod != 0 && in.size == 0) {
					continue
				}
				if _, ok := s.orphans[in.num]; !ok {
					if s.methods&orphanMethod != 0 {
						issue(n, "allocated unlinked file has no validated orphan entry")
					}
					continue
				}
			}
			o, e := s.file(ctx, in, used)
			if e != nil {
				if !isolated(e) {
					return batch, e
				}
				issue(n, e.Error())
				continue
			}
			if s.backup != "" {
				if o.Status == f.Live && !slices.ContainsFunc(o.Links, func(l f.Link) bool { return l.Proven && l.Visibility == f.Visible }) {
					issue(n, "unverified live name on backup geometry")
					continue
				}
				o.Evidence = append(o.Evidence, f.Finding{Check: "ext4 backup geometry", Result: "corroborated", Reason: s.backup})
				if s.descriptorEvidence != "" {
					o.Evidence = append(o.Evidence, f.Finding{Check: "ext4 group table recovery", Result: "corroborated", Reason: s.descriptorEvidence})
				}
			}
			batch.Objects = append(batch.Objects, o)
		}
	}
	if len(batch.Issues) < 128 && s.historyGap(batch.Objects) {
		batch.Issues = append(batch.Issues, f.Finding{Check: "ext4 journal coverage", Result: "incomplete", Reason: s.history.problem})
	}
	batch.Done = pos >= d.inodes && s.methods&aggressiveMethod == 0
	batch.Next = uint64(pos)
	return batch, nil
}

func (Driver) Features() f.Features { return f.Features{Live: true, Deleted: true} }

// Report missing coverage on the batches that used this journal.
// Unrelated later batches must not depend on a previous Next call.
func (s *scanner) historyGap(objects []f.Object) bool {
	h := s.history
	if !s.retainedJournal || h == nil || h.index.Unreadable == 0 && !h.missingChain {
		return false
	}
	for _, o := range objects {
		for _, n := range o.Evidence {
			if n.Check == "journal" && n.Reason == h.problem {
				return true
			}
		}
	}
	return false
}
