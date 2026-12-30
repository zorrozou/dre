package ext4

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"

	"github.com/zorrozou/dre/internal/fs/ext4/jbd2"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

type dirLocation struct {
	dir   directory
	seed  uint32
	index indexRole
}
type change struct {
	ref   jbd2.Reference
	order int
}
type history struct {
	allocations      map[int64]*allocationTrail
	pinned           bool
	retired          map[nameAt][]f.Link
	hints            map[uint32][]inlineHint
	nameLimit        bool
	external, source string
	pages            *pageIndex
	timeline         string
	usage            *u.Index
	view             f.View
	mapping          []f.Run
	index            jbd2.Index
	byBlock          map[uint64][]change
	revoked          map[uint64]int
	problem          string
	missingChain     bool
}

func (s *scanner) openInternal(ctx context.Context, h *history) error {
	d := s.d
	inode, e := d.inodeAt(ctx, int64(d.journalInode))
	if e != nil {
		return e
	}
	if inode.kind != modeFile || inode.links == 0 || inode.flags&inlineFlag != 0 || inode.size < d.block {
		return f.ErrCorrupt
	}
	h.mapping, e = d.mapping(ctx, inode)
	if e != nil {
		return e
	}
	for _, r := range h.mapping {
		if r.State != f.Data {
			return f.ErrGap
		}
	}
	h.view, e = s.vol.Map("journal", inode.size, h.mapping)
	if e != nil {
		return e
	}
	uuid, e := hex.DecodeString(d.id)
	if e != nil {
		return e
	}
	read := jbd2.Scan
	if s.retainedJournal {
		read = jbd2.ScanRetained
	}
	h.index, e = read(ctx, h.view, uuid, d.block, uint64(d.blocks))
	return e
}

func (s *scanner) journal(ctx context.Context) (*history, error) {
	if s.history != nil {
		return s.history, nil
	}
	h := &history{byBlock: make(map[uint64][]change), revoked: make(map[uint64]int)}
	d := s.d
	if !d.metadata {
		h.problem = "historical recovery requires checksummed ext4 metadata"
		s.history = h
		return h, nil
	}
	var e error
	_, attached := journalMember(s.vol)
	switch {
	case d.journalInode == 0 && d.journalUUID != ([16]byte{}):
		h.problem, e = s.attachJournal(ctx, h)
		if e != nil {
			return nil, e
		}
	case attached || d.journalUUID != ([16]byte{}):
		h.problem = "journal configuration does not match this filesystem"
	case d.journalInode == 0:
		h.problem = "no journal identity on filesystem"
	default:
		if e = s.openInternal(ctx, h); e != nil {
			return nil, e
		}
	}
	if h.problem != "" {
		s.history = h
		return h, nil
	}
	return s.indexJournal(ctx, h)
}
func (s *scanner) indexJournal(ctx context.Context, h *history) (*history, error) {
	var e error
	for i, t := range h.index.Transactions {
		for _, b := range t.Revoked {
			if _, ok := h.revoked[b]; !ok {
				h.revoked[b] = i
			}
		}
		for _, r := range t.Blocks {
			h.byBlock[r.Target] = append(h.byBlock[r.Target], change{ref: r, order: i})
		}
	}
	h.usage, e = s.changes(ctx, h)
	if e != nil {
		return nil, e
	}
	if h.index.Unreadable != 0 {
		h.problem = h.index.Barrier
	} else if h.index.Rejected != 0 {
		h.problem = "journal transaction chain stopped: " + h.index.Barrier
	}
	s.history = h
	return h, nil
}
func (h *history) read(ctx context.Context, ref jbd2.Reference, block int64) ([]byte, int64, error) {
	start := int64(ref.LogBlock) * block
	b, ok, e := f.Exact(ctx, h.view, start, block)
	if e != nil {
		return nil, 0, e
	}
	if !ok {
		return nil, 0, f.ErrGap
	}
	if ref.Escaped {
		copy(b, []byte{0xc0, 0x3b, 0x39, 0x98})
	}
	for _, r := range h.mapping {
		if r.Contains(f.Span{Offset: start, Length: block}) {
			return b, r.Physical + (start - r.Offset), nil
		}
	}
	return nil, 0, f.ErrGap
}
func (h *history) blocked(no uint64, order int) bool {
	barrier, ok := h.revoked[no]
	return ok && barrier <= order
}

func (s *scanner) oldLinks(ctx context.Context, h *history, in inode, order int) ([]f.Link, error) {
	links := append([]f.Link(nil), h.retired[nameAt{in.num, order}]...)
	tx := h.index.Transactions[order]
	for _, ref := range tx.Blocks {
		loc, found := s.directories[ref.Target]
		if !found || loc.index != unindexed && loc.index != indexLeaf || h.blocked(ref.Target, order) {
			continue
		}
		b, _, e := h.read(ctx, ref, s.d.block)
		if e != nil {
			return nil, e
		}
		size := len(b) - 12
		if b[size+7] != 0xde || rawCRC(loc.seed, b[:size]) != u32(b, size+8) {
			continue
		}
		b = b[:size]
		for len(b) >= 8 {
			id, n, name, ok := s.d.entry(b)
			if !ok {
				break
			}
			if id == in.num && len(links) < 1024 {
				if path, ok := loc.dir.path.Child(name); ok {
					links = append(links, f.Named(f.Link{Parent: strconv.FormatUint(uint64(loc.dir.num), 10), Visibility: f.Deleted, Reason: "committed directory record, historical ancestors not proven"}, path))
				}
			}
			b = b[n:]
		}
	}
	return s.inlineLinks(ctx, h, in, order, links)
}

// restore pairs the current tombstone with a deletion in the retained log,
// then looks backwards for the nearest live inode of that incarnation. It
// never takes the contents of a presently allocated block for a deleted file.
func (s *scanner) restore(ctx context.Context, now inode, obj *f.Object) (bool, error) {
	h, e := s.journal(ctx)
	if e != nil {
		if isolated(e) || errors.Is(e, jbd2.ErrUnsupported) {
			s.history = &history{problem: "journal unavailable or unsupported"}
			if s.retainedJournal && errors.Is(e, f.ErrGap) {
				s.history.missingChain = true
				s.history.problem = "unreadable internal journal, no verified transaction chain at the head"
			}
			h = s.history
		} else {
			return false, e
		}
	}
	if h.problem != "" {
		obj.Evidence = append(obj.Evidence, f.Finding{Check: "journal", Result: "unknown", Reason: h.problem})
	}
	d := s.d
	block := uint64(now.loc / d.block)
	offset := now.loc % d.block
	deleted := false
	deletedOrder := -1
	var held *closedOrphan
	var lastOpen change
	var terminal bool
	for pos, ch := range h.byBlock[block] {
		if h.blocked(block, ch.order) {
			break
		}
		b, base, e := h.read(ctx, ch.ref, d.block)
		if e != nil {
			return false, e
		}
		if pos == 0 && h.external != "" {
			proof := h.terminalSlot(now, d.block, ch, b)
			obj.Evidence = append(obj.Evidence, proof)
			if proof.Result != "matched" {
				return false, nil
			}
		}
		old, e := d.decodeInode(int64(now.num), base+offset, b[offset:offset+d.inodeSize])
		if e != nil || old.kind != modeFile || old.gen != now.gen {
			return false, nil
		}
		if len(now.bytes) >= 152 && u16(now.bytes, 128) >= 24 {
			if u16(old.bytes, 128) < 24 || !bytes.Equal(now.bytes[144:152], old.bytes[144:152]) {
				return false, nil
			}
		} else if old.gen == 0 {
			return false, nil
		}
		if pos == 0 {
			terminal = bytes.Equal(now.bytes, old.bytes)
		}
		if old.links == 0 && old.dtime == now.dtime {
			if held != nil {
				return false, nil
			}
			deleted = true
			deletedOrder = ch.order
			continue
		}
		if !deleted {
			return false, nil
		}
		if old.links == 0 {
			if !terminal || !now.deleted || now.dtime == 0 || ch.order-deletedOrder >= maxCloseWindow || h.external != "" || h.usage == nil {
				return false, nil
			}
			if held == nil {
				lastOpen = ch
				held = &closedOrphan{blockSize: d.block, last: old, latest: ch.order, release: deletedOrder}
			}
			if !held.observe(now, old, ch.order) {
				return false, nil
			}
			held.unlink = ch.order
			continue
		}
		if old.dtime != 0 {
			return false, nil
		}
		if held != nil {
			if !held.confirmEdits(old, now) {
				return false, nil
			}
			proof, e := held.prove(ctx, s.d, h, old, ch.order)
			if e != nil {
				if !isolated(e) {
					return false, e
				}
				obj.Evidence = append(obj.Evidence, f.Finding{Check: "orphan release", Result: "unknown", Reason: "incomplete or inconsistent committed membership and release"})
				return false, nil
			}
			obj.Evidence = append(obj.Evidence, proof)
			if held.edits > 0 && held.last.flags == extentFlag {
				obj.Evidence = append(obj.Evidence, f.Finding{Check: "post-unlink extent version", Result: "matched", Reason: fmt.Sprintf("%d version changes after unlink, revision %d at transaction %d, final size and allocation checked, written runs refer to the data device, no former name inferred", held.edits, changeCounter(held.last.bytes), h.index.Transactions[held.latest].Sequence)})
				converted := false
				if original, ok := committedEditRoot(old, d.block); ok && original.written() != original.n {
					for _, step := range held.reservationFills(old, d.block, original) {
						run, order := step.run, step.order
						converted = true
						n := min(run.count*d.block, held.last.size-run.logical*d.block)
						obj.Evidence = append(obj.Evidence, f.Finding{Check: "post-unlink reservation conversion", Result: "matched", Reason: fmt.Sprintf("%d logical bytes at %d converted in place at transaction %d, same written mapping confirmed in a later revision, original content unverified", n, run.logical*d.block, h.index.Transactions[order].Sequence)})
					}
				}
				if m, valid := committedEditRoot(held.last, d.block); valid {
					if m.written() != m.n {
						detail := "all observed extent states and addresses matched"
						if converted {
							detail = "remaining unwritten ranges kept their logical and physical addresses"
						}
						obj.Evidence = append(obj.Evidence, f.Finding{Check: "post-unlink unwritten reservations", Result: "matched", Reason: fmt.Sprintf("%d logical bytes are zero in %d unwritten extents; %s; reserved bytes are not copied", m.reservedBytes(held.last.size, d.block), m.n-m.written(), detail)})
					}
					if lead, tail := m.boundaries(held.last, d.block); lead > 0 || tail > 0 {
						obj.Evidence = append(obj.Evidence, f.Finding{Check: "post-unlink sparse boundaries", Result: "matched", Reason: fmt.Sprintf("%d leading and %d trailing sparse bytes; size and the complete allocation map agree before and after unlink; read gaps are not sparse bytes", lead, tail)})
					}
				}
				if layout, ok := readEditLayout(held.last, d.block); ok && layout.end() > layout.blocks {
					obj.Evidence = append(obj.Evidence, f.Finding{Check: "post-unlink interior holes", Result: "matched", Reason: fmt.Sprintf("%d full sparse blocks bounded by written extents in the final committed root; missing data is not a hole", layout.end()-layout.blocks)})
				}
				if held.indexPages > 1 {
					obj.Evidence = append(obj.Evidence, f.Finding{Check: "post-unlink extent tree", Result: "matched", Reason: fmt.Sprintf("%d final written extents, %d index pages and depth %d, inode-seeded checksums, fixed split points and physical prefixes verified at every retained update, all index pages revoked at close", held.leafRuns, held.indexPages, u16(held.last.bytes, 46))})
				} else if held.leafRuns > 0 {
					obj.Evidence = append(obj.Evidence, f.Finding{Check: "post-unlink extent leaf", Result: "matched", Reason: fmt.Sprintf("%d final written extents, inode-seeded leaf, allocation and physical prefixes checked across every retained update, index revoked at close and excluded from content", held.leafRuns)})
				} else if held.fragmented(old) {
					obj.Evidence = append(obj.Evidence, f.Finding{Check: "post-unlink extent layout", Result: "matched", Reason: fmt.Sprintf("%d final allocated extents with consistent physical prefixes and per-group allocation and release bitmaps", u16(held.last.bytes, 42))})
				}
				if grouped, decrease := held.groupedChange(); grouped && !decrease {
					obj.Evidence = append(obj.Evidence, f.Finding{Check: "intermediate extent versions", Result: "unknown", Reason: "multiple version increments between committed fixed roots; no intermediate bytes or write order inferred"})
				} else if grouped {
					obj.Evidence = append(obj.Evidence, f.Finding{Check: "intermediate extent versions", Result: "unknown", Reason: "two version increments in a committed length decrease with a matching release bitmap, intermediate bytes are not established"})
				}
				return s.restoreVersion(ctx, h, now, held.last, lastOpen, held.latest, obj, "last committed mapping before close")
			}
			if held.edits > 0 {
				// The closing bytes were committed after unlink. Never attach
				// the earlier linked name to that later, unnamed value.
				obj.Evidence = append(obj.Evidence, f.Finding{Check: "post-unlink inline version", Result: "matched", Reason: fmt.Sprintf("%d inline edits after unlink, revision %d at transaction %d matches released value, name not inferred", held.edits, changeCounter(held.last.bytes), h.index.Transactions[held.latest].Sequence)})
				return s.restoreVersion(ctx, h, now, held.last, lastOpen, held.latest, obj, "last committed inline value before close")
			}
			// Use the last linked mapping and its original directory evidence.
			// Check allocation changes from that version, including the open interval.
			if earlier, record, why, err := held.earlierIndirect(ctx, d, h, old, ch); err == nil {
				obj.Evidence = append(obj.Evidence, why)
				return s.restoreVersion(ctx, h, now, earlier, record, record.order, obj, "earlier matching inode and indirect block, confirmed unlink and delayed release")
			} else if !isolated(err) {
				return false, err
			}
			return s.restoreVersion(ctx, h, now, old, ch, ch.order, obj, "confirmed unlink and delayed release")
		}
		if h.pinned {
			index := int64(now.num) - 1
			stable, err := s.stableAllocation(ctx, h, index/d.ipg, index%d.ipg, deletedOrder, !now.deleted)
			if err != nil {
				return false, err
			}
			if !stable {
				obj.Evidence = append(obj.Evidence, allocationIssue(int64(now.num)))
				return false, nil
			}
		}
		return s.restoreVersion(ctx, h, now, old, ch, deletedOrder, obj, "deletion")
	}
	return false, nil
}

func (s *scanner) restoreVersion(ctx context.Context, h *history, now, old inode, ch change, deletedOrder int, obj *f.Object, event string) (bool, error) {
	d := s.d
	old.deleted = true
	runs, e := s.historicalRuns(ctx, h, old, ch.order, obj)
	if e != nil {
		return false, e
	}
	if old.flags&inlineFlag != 0 && h.external != "" {
		// The inode in this transaction is on the journal device.
		// Only its inline bytes live there. Extents always target data.
		for i := range runs {
			if runs[i].State == f.Data {
				runs[i].Member = h.external
			}
		}
	}
	if old.flags&inlineFlag == 0 {
		for _, r := range runs {
			if r.State != f.Data {
				continue
			}
			for b := r.Physical / d.block; b <= (r.Physical+r.Length-1)/d.block; b++ {
				if h.blocked(uint64(b), ch.order) {
					if at := h.revoked[uint64(b)]; at >= 0 && at < len(h.index.Transactions) {
						obj.Evidence = append(obj.Evidence, f.Finding{Check: "journal data revocation", Result: "conflict", Reason: fmt.Sprintf("block %d revoked in transaction %d, ordinary recovery withheld", b, h.index.Transactions[at].Sequence)})
					}
					return s.revokedMatch(ctx, h, now, old, ch, deletedOrder, runs, obj)
				}
			}
		}
	}
	if old.flags&inlineFlag == 0 && deletedOrder >= 0 && h.usage != nil {
		var blocked int64
		runs, blocked, e = h.usage.RestrictDeleted(ctx, d.member, h.stamp(deletedOrder), "", runs)
		if e != nil {
			return false, e
		}
		if blocked > 0 {
			obj.Evidence = append(obj.Evidence, f.Finding{Check: "post-deletion reuse", Result: "conflict", Reason: fmt.Sprintf("%d bytes withheld due to later journal targets or allocation changes after transaction %d", blocked, h.index.Transactions[deletedOrder].Sequence)})
		}
	}
	if old.links == 0 {
		obj.Links = nil
	} else {
		links, e := s.oldLinks(ctx, h, now, ch.order)
		if e != nil {
			return false, e
		}
		if h.nameLimit {
			obj.Evidence = append(obj.Evidence, f.Finding{Check: "inline directory history", Result: "unknown", Reason: "retained name table exceeds index limit"})
		}
		if len(links) > 0 {
			obj.Links = links
		}
	}
	tx := h.index.Transactions[ch.order]
	if h.source != "" {
		obj.Evidence = append(obj.Evidence, f.Finding{Check: "external journal", Result: "bound", Reason: h.source})
	}
	obj.Size = old.size
	obj.Runs = runs
	obj.Key.Snapshot = fmt.Sprintf("jbd2-%08x", tx.Sequence)
	head := "recorded"
	if h.pinned {
		head = "selected"
	}
	obj.Evidence = append(obj.Evidence, f.Finding{Check: "journal", Result: "passed", Reason: fmt.Sprintf("committed transaction %d, journal block %d, inode %d generation %d and %s matched, transaction starts at %d, commits at %d, occupies %d ring blocks, %s head %d", tx.Sequence, ch.ref.LogBlock, now.num, now.gen, event, tx.Start, tx.Commit, tx.LogBlocks, head, h.index.Head)})
	return true, nil
}
