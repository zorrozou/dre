package ext4

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"sort"

	"github.com/zorrozou/dre/internal/fs/ext4/jbd2"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func replayGeometry(ctx context.Context, m f.Member, fast, replayed bool) (geometry, f.Probe, error) {
	b, ok, e := f.Exact(ctx, m.View, 1024, 1024)
	if e != nil || !ok {
		return geometry{}, f.Probe{Reason: "incomplete ext4 header"}, e
	}
	return decodeState(b, m.Size, false, true, fast, replayed)
}

type replayState struct {
	survey  bool
	point   *uint32
	journal []f.Span
	window  *jbd2.FastWindow
	before  *disk
	h       *history
	log     jbd2.Active
	overlay *f.ReplayView
	proof   f.Finding
}

func (d *disk) replayMapping(ctx context.Context) ([]f.Run, error) {
	n := int64(d.journalInode)
	in, e := d.inodeAt(ctx, n)
	if e != nil {
		return nil, e
	}
	if n != 8 || in.kind != modeFile || in.flags&(inlineFlag|encryptedFlag|eaInodeFlag|4) != 0 || in.dtime != 0 || in.links != 1 || in.size < 4*d.block || in.size%d.block != 0 || in.size > 1<<30 {
		return nil, f.ErrCorrupt
	}
	runs, e := d.mapping(ctx, in)
	if e != nil {
		return nil, e
	}
	seen := map[int64]bool{}
	for _, r := range runs {
		if r.State != f.Data || r.Member != d.member.ID || r.Physical%d.block != 0 || r.Length%d.block != 0 {
			return nil, f.ErrCorrupt
		}
		for j := r.Physical; j < r.Physical+r.Length; j += d.block {
			if seen[j] {
				return nil, f.ErrCorrupt
			}
			seen[j] = true
		}
	}
	if len(runs) == 0 || runs[len(runs)-1].End() != in.size {
		return nil, f.ErrCorrupt
	}
	return runs, nil
}

// Map a payload only through the verified journal mapping. Every block
// must fit inside one real extent, including the escaped magic prefix.
func logPhysical(runs []f.Run, position, size int64) (int64, error) {
	k := sort.Search(len(runs), func(i int) bool { return runs[i].End() > position })
	if k == len(runs) || !runs[k].Contains(f.Span{Offset: position, Length: size}) {
		return 0, f.ErrCorrupt
	}
	return runs[k].Physical + position - runs[k].Offset, nil
}

func (r *replayState) build(ctx context.Context, v f.Volume) error {
	d := r.before
	id, e := hex.DecodeString(d.id)
	if e != nil {
		return f.ErrCorrupt
	}
	h := &history{byBlock: map[uint64][]change{}, revoked: map[uint64]int{}}
	var log jbd2.Active
	if d.journalInode == 0 {
		if r.window != nil || d.journalUUID == ([16]byte{}) {
			return f.ErrCorrupt
		}
		why, err := (&scanner{d: d, vol: v}).mapJournalDevice(ctx, h)
		if err != nil {
			return err
		}
		if why != "" {
			return fmt.Errorf("%s: %w", why, f.ErrCorrupt)
		}
		log, e = jbd2.ActiveExternal(ctx, h.view, d.journalUUID[:], id, d.block, uint64(d.blocks))
		if e != nil {
			return e
		}
		h.bindDevice(d)
		if e = d.corroborate(ctx, h, log); e != nil {
			return e
		}
	} else {
		if len(v.Members()) != 1 {
			return fmt.Errorf("internal journal with unexpected attachment: %w", f.ErrCorrupt)
		}
		h.mapping, e = d.replayMapping(ctx)
		if e != nil {
			return e
		}
		h.view, e = v.Map("pending-jbd2", h.mapping[len(h.mapping)-1].End(), h.mapping)
		if e != nil {
			return e
		}
		if r.window == nil {
			log, e = jbd2.ActiveLog(ctx, h.view, id, d.block, uint64(d.blocks))
		} else {
			log, *r.window, e = jbd2.FastLog(ctx, h.view, id, d.block, uint64(d.blocks))
		}
		if e != nil {
			return e
		}
	}
	// Even a latest-state request against an independent device may
	// only deliver committed payloads. Never substitute home data when
	// the companion contains metadata only.
	if h.external != "" && !r.survey && r.point == nil {
		latest := log.Index.Transactions[0].Sequence
		r.point = &latest
	}
	runs := h.mapping
	head := log.Index.Head
	var later []jbd2.Transaction
	if r.point != nil {
		log, later, e = log.Through(*r.point)
		if e != nil {
			return e
		}
	}
	h.pinned = r.point != nil
	h.index = log.Index
	r.log, r.h = log, h
	protected := map[uint64]bool{}
	for _, m := range runs {
		if m.Member != d.member.ID {
			continue
		}
		for i := int64(0); i < m.Length; i += d.block {
			protected[uint64((m.Physical+i)/d.block)] = true
		}
	}
	var mask map[uint64]bool
	if r.point != nil {
		mask, e = r.laterTargets(ctx, later, protected)
		if e != nil {
			return e
		}
	}
	// Newest winner first. A revoke also wins over any older write.
	touched := map[uint64]bool{}
	var patches []f.Run
	revokes := 0
	for i, tx := range log.Index.Transactions {
		if e := ctx.Err(); e != nil {
			return e
		}
		for _, w := range tx.Revoked {
			if protected[w] || w < uint64(d.first) {
				return f.ErrCorrupt
			}
			if i < log.Pending {
				if d.metadataBlock(int64(w)) {
					return f.ErrCorrupt
				}
				if r.point != nil && !touched[w] {
					mask[w] = true
				}
				touched[w] = true
				revokes++
			}
		}
		for _, w := range tx.Blocks {
			if protected[w.Target] || w.Target < uint64(d.first) {
				return f.ErrCorrupt
			}
			if i >= log.Pending || touched[w.Target] {
				continue
			}
			touched[w.Target] = true
			delete(mask, w.Target)
			at, e := logPhysical(runs, int64(w.LogBlock)*d.block, d.block)
			if e != nil {
				return e
			}
			from := int64(w.Target) * d.block
			why := fmt.Sprintf("read-only replay transaction %d tag %d target %d", tx.Sequence, w.LogBlock, w.Target)
			row := f.Run{Span: f.Span{Offset: from, Length: d.block}, State: f.Data, Physical: at, Member: runs[0].Member, Reason: why}
			if w.Escaped {
				mark := row
				mark.Length = 4
				mark.Physical, e = logPhysical(runs, int64(tx.Start)*d.block, 4)
				if e != nil {
					return e
				}
				mark.Reason += ", verified JBD2 header prefix"
				patches = append(patches, mark)
				row.Offset += 4
				row.Physical += 4
				row.Length -= 4
			}
			patches = append(patches, row)
		}
	}
	if r.point != nil {
		r.overlay, e = r.pinnedView(ctx, v, patches, mask)
	} else {
		r.overlay, e = v.Replay(ctx, "pending-ext4", d.member.ID, patches)
	}
	if e != nil {
		return e
	}
	r.proof = f.Finding{Check: "ext4 read-only replay", Result: "verified", Reason: fmt.Sprintf("journal start %d sequence %d, %d active commits, %d earlier commits, end %d, %d revocations, %d source ranges, incomplete tail %t, prior boundary %t", log.Start, log.FirstSequence, log.Pending, len(log.Index.Transactions)-log.Pending, log.Index.Head, revokes, len(patches), log.Incomplete, log.Epoch)}
	if r.point != nil {
		r.proof.Reason += fmt.Sprintf(", selected transaction %d inclusive, %d later commits excluded, full head %d, %d masked blocks, journal payloads only", *r.point, len(later), head, len(mask))
	}
	return nil
}

func (r *replayState) check(ctx context.Context, d *disk) error {
	old := r.before
	if d.id != old.id || d.groups != old.groups || d.block != old.block || d.blocks != old.blocks {
		return f.ErrCorrupt
	}
	src, e := old.read(ctx, 1024, 1024)
	if e != nil {
		return e
	}
	dst, e := d.read(ctx, 1024, 1024)
	if e != nil {
		return e
	}
	if r.window != nil && u16(dst, 58)&2 != 0 {
		r.proof.Reason += fmt.Sprintf(", replayed superblock reports filesystem errors (%d)", u32(dst, 0x194))
		r.proof.Result = "warning"
	}
	if !bytes.Equal(fixedGeometry(src), fixedGeometry(dst)) {
		return f.ErrCorrupt
	}
	written := map[int64]bool{}
	for _, tx := range r.log.Index.Transactions[:r.log.Pending] {
		for _, ref := range tx.Blocks {
			written[int64(ref.Target)] = true
		}
	}
	for i, g := range d.groupsData {
		if g.invalid || old.groupsData[i].invalid || !sameLocations(g, old.groupsData[i]) {
			return f.ErrCorrupt
		}
		for _, ino := range []bool{false, true} {
			// Lazy bitmaps supply no allocation witness. Permit only an
			// unchanged, still uninitialized bitmap with no log writes.
			bit, addr := uint16(2), g.blockMap
			if ino {
				bit, addr = 1, g.inodeMap
			}
			if g.flags&bit != 0 {
				if old.groupsData[i].flags&bit == 0 || written[addr] {
					return fmt.Errorf("uninitialized bitmap changed: %w", f.ErrCorrupt)
				}
				continue
			}
			if _, e = d.allocation(ctx, int64(i), 0, ino); e != nil {
				return e
			}
		}
	}
	if r.h.external != "" {
		if r.log.Epoch || r.point == nil || d.journalInode != 0 || d.journalUUID != old.journalUUID || d.member.ID == r.h.external {
			return f.ErrCorrupt
		}
	} else {
		again, e := d.replayMapping(ctx)
		if e != nil {
			return e
		}
		if !slices.Equal(again, r.h.mapping) {
			return fmt.Errorf("journal mapping changed: %w", f.ErrCorrupt)
		}

	}
	if r.log.Epoch {
		// Before using history across a mount boundary, every latest retained
		// metadata page must agree with the pre-replay home copy. User blocks
		// are never used to prove metadata identity.
		seen := map[uint64]bool{}
		count := 0
		for _, tx := range r.log.Index.Transactions[r.log.Pending:] {
			for _, n := range tx.Revoked {
				seen[n] = true
			}
			for _, w := range tx.Blocks {
				b := int64(w.Target)
				if seen[w.Target] || b == d.first || !d.metadataBlock(b) {
					continue
				}
				seen[w.Target] = true
				home, e := old.read(ctx, b*d.block, d.block)
				if e != nil {
					return e
				}
				copy, _, e := r.h.read(ctx, w, d.block)
				if e != nil {
					return e
				}
				if !bytes.Equal(home, copy) {
					return fmt.Errorf("prior metadata differs at %d: %w", b, f.ErrCorrupt)
				}
				count++
			}
		}
		if count < 3 {
			return fmt.Errorf("prior metadata boundary not corroborated: %w", f.ErrCorrupt)
		}
		r.proof.Reason += fmt.Sprintf(", %d pre-replay metadata pages matched", count)
	}
	return nil
}

func (cfg Driver) openReplay(ctx context.Context, v f.Volume, p f.Probe) (f.Scanner, error) {
	if cfg.backup || len(v.Members()) != 1 && !cfg.deviceReplay() || cfg.methods == 0 {
		return nil, f.ErrRange
	}
	src, e := dataMember(v)
	if e != nil {
		return nil, e
	}
	stop := func(stage string, e error) (f.Scanner, error) {
		if e != nil && !isolated(e) && !errors.Is(e, jbd2.ErrUnsupported) && !errors.Is(e, jbd2.ErrOwner) {
			return nil, e
		}
		if e != nil {
			stage += ": " + e.Error()
		}
		return &f.ObjectList{Issues: []f.Finding{{Check: "ext4 read-only replay", Result: "unavailable", Reason: stage}}}, nil
	}
	before, e := cfg.readDisk(ctx, src, p, 0)
	if e != nil {
		return stop("original geometry", e)
	}
	r := &replayState{before: before, point: cfg.replayAt}
	if cfg.fastCommit {
		r.window = &jbd2.FastWindow{}
	}
	if e = r.build(ctx, v); e != nil {
		return stop("invalid or unsupported active chain", e)
	}
	m := r.overlay.Member()
	logical, e := f.NewVolume(v.ID(), m.Version, []f.Member{m})
	if e != nil {
		return stop("invalid replay mapping", e)
	}
	cfg.replayed = true
	d, e := cfg.readDisk(ctx, m, p, 0)
	if e != nil {
		return stop("replayed geometry", e)
	}
	if e = r.check(ctx, d); e != nil {
		return stop("inconsistent replay metadata", e)
	}
	s := &scanner{methods: cfg.methods, d: d, vol: logical, directories: make(map[uint64]dirLocation), links: make(map[uint32][]f.Link)}
	if _, e = s.indexJournal(ctx, r.h); e != nil {
		return stop("allocation history", e)
	}
	var why string
	if r.h.external == "" {
		why, e = s.secondaryReady(ctx)
	} else {
		// No journal inode exists on this volume. The companion header
		// and its single user were checked before constructing the overlay.
		why, e = s.checkRoot(ctx, 2)
	}
	if e != nil || why != "" {
		return stop("replayed root: "+why, e)
	}
	issues, e := d.reserveSystems(ctx)
	if e != nil {
		return stop("replayed system reservations", e)
	}
	s.issues = append(s.issues, issues...)
	if e = s.names(ctx); e != nil {
		return stop("replayed directories", e)
	}
	if e = s.prepareOrphans(ctx); e != nil {
		return stop("replayed orphan list", e)
	}
	// From this point forward no ordinary extent, including a digest
	// request, may claim journal storage. Historical tag references
	// already have their own verified mappings to those bytes.
	for _, run := range r.h.mapping {
		if run.Member != d.member.ID {
			continue
		}
		for i := int64(0); i < run.Length; i += d.block {
			d.reservedBlocks[(run.Physical+i)/d.block] = true
		}
	}
	if cfg.fastCommit {
		list, e := r.fastFiles(ctx, s, cfg.target)
		if e != nil {
			return stop("fast commit", e)
		}
		return r.project(list), nil
	}
	var result f.Scanner = s
	if cfg.target == nil && cfg.methods&journalMethod != 0 {
		if e = r.directoryHints(ctx, s); e != nil {
			return stop("historical directory hints", e)
		}
		result, e = r.transitions(ctx, s, cfg.emptyOnly)
		if e != nil {
			return stop("replayed transitions", e)
		}
	}
	if cfg.target != nil {
		if d.orphanPresent && (s.orphans == nil || len(s.orphans) != 0) {
			return stop("unresolved or active orphan list", nil)
		}
		result, e = s.checkedExpected(ctx, *cfg.target, true)
		if e != nil {
			return stop("targeted replay", e)
		}
	}
	return r.project(result), nil
}

func (r *replayState) project(source f.Scanner) f.Scanner {
	return f.ScanFunc(func(ctx context.Context, cursor uint64, limit int) (f.Batch, error) {
		batch, e := source.Next(ctx, cursor, limit)
		if e != nil {
			return f.Batch{}, e
		}
		if cursor == 0 && r.log.Incomplete && len(batch.Issues) < 128 {
			batch.Issues = append(batch.Issues, f.Finding{Check: "ext4 active journal tail", Result: "incomplete", Reason: "last descriptor lacks a valid commit, retained only preceding complete transactions"})
		}
		if r.point != nil {
			for _, o := range batch.Objects {
				if o.Key.Snapshot != "" || len(batch.Issues) >= 128 {
					continue
				}
				for _, v := range o.Evidence {
					if v.Check == "committed slot allocation" {
						batch.Issues = append(batch.Issues, v)
						break
					}
				}
			}
			batch.Objects = slices.DeleteFunc(batch.Objects, func(o f.Object) bool { return o.Key.Snapshot == "" || o.Status == f.Live })
		}
		for i := range batch.Objects {
			o := &batch.Objects[i]
			o.Runs, e = r.translate(ctx, o)
			if e != nil {
				return f.Batch{}, e
			}
			if r.h.external != "" && !slices.ContainsFunc(o.Evidence, func(a f.Finding) bool { return a.Check == "external journal" && a.Result == "bound" }) {
				o.Evidence = append(o.Evidence, f.Finding{Check: "external journal", Result: "bound", Reason: r.h.source})
			}
			o.Evidence = append(o.Evidence, r.proof)
			if r.point != nil {
				r.pinObject(o)
			} else if o.Key.Snapshot == "" {
				o.Key.Snapshot = "replay"
			} else {
				o.Key.Snapshot = "replay-" + o.Key.Snapshot
			}
		}
		return batch, nil
	})
}
