package ext4

import (
	"bytes"
	"errors"
	"strconv"
	"strings"

	"github.com/zorrozou/dre/internal/fs/ext4/jbd2"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Read historical metadata only after the inventory of current and released
// pages is complete. An unrecoverable name does not remove a present-day clue.
func (s *dirSurvey) inspectHistory(vol f.Volume, files bool) error {
	d := s.d
	if !d.metadata || !d.filetype || d.journalInode == 0 || d.journalUUID != ([16]byte{}) {
		s.issue("directory history requires a checksummed, typed filesystem with an internal journal")
		return nil
	}
	scan := scanner{d: d, vol: vol}
	h, e := scan.journal(s.ctx)
	if e != nil {
		if isolated(e) || errors.Is(e, jbd2.ErrUnsupported) {
			s.issue("unavailable or unsupported directory journal")
			return nil
		}
		return e
	}
	if h.problem != "" || h.index.Rejected != 0 || len(h.index.Transactions) < 2 {
		s.issue("directory history needs two contiguous, verified journal commits")
		return nil
	}
	if e = h.buildPages(s.ctx, d.id); e != nil {
		if isolated(e) {
			s.issue("ambiguous directory history")
			return nil
		}
		return e
	}
	// Preserve observed raw relationships. A historical page must never
	// silently override a current name or disambiguate competing roots.
	count := map[string]int{}
	known := map[string]bool{}
	pages := map[int64]int{}
	for i, p := range s.report.Pages {
		if p.State == "active" && p.Checksum == "passed" && p.InodeRecord == nil {
			pages[p.Offset/d.block] = i
		}
		if p.Parent != "" {
			count[p.Owner]++
		}
	}
	for _, x := range s.report.Entries {
		if x.Kind == "directory" {
			known[x.Object] = true
		}
	}
	reader := &directoryLog{s, formerFiles{h: h, d: d}}
	missing := 0
	byParent := map[string]map[uint32]int{}
	for i, p := range s.report.Pages {
		if p.State != "released" || p.Parent == "" || known[p.Owner] {
			continue
		}
		missing++
		if count[p.Owner] != 1 || p.Checksum != "passed" || p.Parent == p.Owner {
			continue
		}
		id, err := strconv.ParseUint(p.Owner, 10, 32)
		if err != nil {
			return f.ErrCorrupt
		}
		if byParent[p.Parent] == nil {
			byParent[p.Parent] = map[uint32]int{}
		}
		byParent[p.Parent][uint32(id)] = i
	}
	initial := len(s.report.Entries)
	for i, p := range s.report.Pages {
		if e = s.ctx.Err(); e != nil {
			return e
		}
		want := byParent[p.Owner]
		if p.Kind != "root" && p.Kind != "index-root" || p.State != "active" || p.Checksum != "passed" || count[p.Owner] != 1 || len(want) == 0 {
			continue
		}
		if p.Kind == "index-root" {
			e = reader.indexHistory(i, want, pages)
		} else {
			e = reader.parent(i, want)
		}
		if e != nil {
			if !isolated(e) {
				return e
			}
			s.issue("journal parent proof unavailable for directory inode %s", p.Owner)
		}
	}
	if n := missing - (len(s.report.Entries) - initial); n > 0 {
		s.issue("%d released directories lack corroborated names", n)
	}
	if files {
		return reader.fileHistory(count)
	}
	return nil
}

type directoryLog struct {
	*dirSurvey
	reader formerFiles
}

// No recovery by substituting a current page for an earlier journal copy.
func (l *directoryLog) exact(block, order uint64) ([]byte, int64, pageRecord, error) {
	b, base, rec, e := l.reader.page(l.ctx, block, order)
	if e != nil {
		return nil, 0, rec, e
	}
	if rec.Order != order || rec.Value.Escaped {
		return nil, 0, rec, f.ErrGap
	}
	return b, base, rec, nil
}

// Old and new inodes must appear in their respective commits. Validate
// the inode checksum, the group descriptor and the allocation transition.
func (l *directoryLog) record(no uint32, order uint64, released bool) (inode, error) {
	return l.loggedInode(no, order, released, modeDir)
}
func (l *directoryLog) loggedInode(no uint32, order uint64, released bool, kind uint16) (inode, error) {
	d := l.d
	if no == 0 || int64(no) > d.inodes || d.systemInode(no) {
		return inode{}, f.ErrCorrupt
	}
	gi, idx := (int64(no)-1)/d.ipg, (int64(no)-1)%d.ipg
	g := d.groupsData[gi]
	addr := uint64(g.table + idx*d.inodeSize/d.block)
	off := idx * d.inodeSize % d.block
	page, base, _, e := l.exact(addr, order)
	if e != nil {
		return inode{}, e
	}
	in, e := d.decodeInode(int64(no), base+off, page[off:off+d.inodeSize])
	if e != nil {
		return inode{}, e
	}
	if in.kind != kind || in.flags&(inlineFlag|encryptedFlag|eaInodeFlag|4|extentFlag) != extentFlag {
		return inode{}, f.ErrCorrupt
	}
	if released {
		if in.links != 0 || in.dtime == 0 || in.size != 0 {
			return inode{}, f.ErrCorrupt
		}
	} else if kind == modeFile {
		if in.links != 1 || in.dtime != 0 {
			return inode{}, f.ErrCorrupt
		}
	} else if in.links < 2 || in.dtime != 0 || in.size < d.block || in.size%d.block != 0 {
		return inode{}, f.ErrCorrupt
	}
	bits, e := l.reader.bitmap(l.ctx, gi, order, released || kind == modeFile)
	if e != nil {
		return inode{}, e
	}
	if used := bits[idx/8]&(1<<uint(idx%8)) != 0; used == released {
		return inode{}, f.ErrCorrupt
	}
	return in, nil
}

// Only direct, written extents are accepted here. The first logical block
// must identify the same root as the inventory, without reading home data
// through a historical pointer.
func (l *directoryLog) mapsRoot(in inode, root uint64) bool {
	b := in.bytes
	if len(b) < 100 || u16(b, 40) != 0xf30a || u16(b, 44) != 4 || u16(b, 46) != 0 {
		return false
	}
	n := int(u16(b, 42))
	if n < 1 || n > 4 {
		return false
	}
	var next int64
	var prev [4]f.Span
	for i := 0; i < n; i++ {
		off := 52 + i*12
		start := int64(u32(b, off))
		length := int64(u16(b, off+4))
		block := int64(u16(b, off+6))<<32 | int64(u32(b, off+8))
		if start != next || length == 0 || length > 32768 || block <= 0 || block > l.d.blocks-length || i == 0 && uint64(block) != root {
			return false
		}
		for _, r := range prev[:i] {
			if r.Offset < block+length && block < r.End() {
				return false
			}
		}
		prev[i] = f.Span{Offset: block, Length: length}
		next += length
	}
	return next == in.size/l.d.block
}

// A journal page contains authoritative rows and stale padding. Accept
// only whole rows of a single-block parent. Repeated names or directory
// numbers within that parent cannot settle identity.
type committedName struct {
	number uint32
	at     int
	name   string
}

func (l *directoryLog) names(p []byte, in inode, parent string) ([]committedName, error) {
	if in.size != l.d.block || in.flags&0x1000 != 0 || !checkedLeaf(p, in.seed) {
		return nil, f.ErrCorrupt
	}
	id, up, ok := l.dots(p)
	if !ok || id != in.num || inodeText(up) != parent || u16(p, 16) < 12 {
		return nil, f.ErrCorrupt
	}
	body := p[:len(p)-12]
	if e := l.rows(body, -1); e != nil {
		return nil, e
	}
	taken := map[string]bool{}
	kinds := map[uint32]byte{}
	var out []committedName
	for j := 0; j < len(body); {
		n, w, raw, _ := l.d.entry(body[j:])
		if j >= 24 && n != 0 {
			if strings.ContainsAny(raw, "/\x00") {
				return nil, f.ErrCorrupt
			}
			if raw == "." || raw == ".." || taken[raw] || n == in.num || n == up {
				return nil, f.ErrCorrupt
			}
			taken[raw] = true
			kind := body[j+7]
			if prev, seen := kinds[n]; seen && (prev == 2 || kind == 2) {
				return nil, f.ErrCorrupt
			}
			kinds[n] = kind
			out = append(out, committedName{n, j, raw})
		}
		j += w
	}
	return out, nil
}

// Retain at most two decoded pages. A later use of either the name or
// the directory slot prevents promotion, even after it disappears again.
const maxParentVersions = 64

type parentVersion struct {
	at       int
	base     int64
	logBlock uint32
	data     []byte
	record   inode
	names    []committedName
}

func (l *directoryLog) version(p f.DirectoryPage, now inode, at int) (parentVersion, error) {
	h := l.reader.h
	block := uint64(p.Offset / l.d.block)
	if h.blocked(block, at) {
		return parentVersion{}, f.ErrGap
	}
	rank := h.stamp(at).Order
	raw, base, rec, e := l.exact(block, rank)
	if e != nil {
		return parentVersion{}, e
	}
	logged, e := l.record(now.num, rank, false)
	if e != nil {
		return parentVersion{}, e
	}
	if !identity(now).matches(logged) || !l.mapsRoot(logged, block) {
		return parentVersion{}, f.ErrCorrupt
	}
	rows, e := l.names(raw, logged, p.Parent)
	if e != nil {
		return parentVersion{}, e
	}
	return parentVersion{at, base, rec.Value.LogBlock, raw, logged, rows}, nil
}

// Begin with an exact match to the current root and inode. Never step
// across a missing parent version, a different lifetime or a revocation.
// An older failure does not invalidate a newer, independently proved pair.
func (l *directoryLog) parent(home int, want map[uint32]int) error {
	h, d := l.reader.h, l.d
	p := l.report.Pages[home]
	refs := h.byBlock[uint64(p.Offset/d.block)]
	if len(refs) < 2 {
		return f.ErrGap
	}
	local, e := d.read(l.ctx, p.Offset, d.block)
	if e != nil {
		return e
	}
	num := u32(local, 0)
	if inodeText(num) != p.Owner {
		return f.ErrCorrupt
	}
	now, used, e := l.inode(num)
	if e != nil {
		return e
	}
	if !used || now.kind != modeDir || inodeText(now.gen) != p.Generation {
		return f.ErrCorrupt
	}
	next, e := l.version(p, now, refs[0].order)
	if e != nil {
		return e
	}
	if !bytes.Equal(next.data, local) || !bytes.Equal(next.record.bytes, now.bytes) {
		return f.ErrCorrupt
	}
	remaining := map[uint32]bool{}
	occupied := map[string]bool{}
	for i := 1; i < len(refs) && len(want) > 0; i++ {
		if e = l.ctx.Err(); e != nil {
			return e
		}
		if i >= maxParentVersions {
			l.issue("directory inode %s reached the %d version limit", p.Owner, maxParentVersions)
			return nil
		}
		if refs[i].order <= next.at || refs[i].order-next.at > 17 {
			l.issue("directory inode %s has parent versions outside the checked interval", p.Owner)
			return nil
		}
		for _, x := range next.names {
			remaining[x.number] = true
			occupied[x.name] = true
		}
		old, e := l.version(p, now, refs[i].order)
		if e != nil {
			return e
		}
		if e = l.pair(home, num, old, next, want, remaining, occupied, nil); e != nil {
			return e
		}
		next = old
	}
	return nil
}

func (l *directoryLog) pair(home int, num uint32, old, next parentVersion, want map[uint32]int, remaining map[uint32]bool, occupied map[string]bool, index *f.DirectoryIndexProof) error {
	p := l.report.Pages[home]
	h, d := l.reader.h, l.d
	pos := next.at
	live, dead := h.stamp(old.at).Order, h.stamp(pos).Order
	tx := h.index.Transactions
	j := &f.DirectoryJournal{Index: index, HomePage: home, LogBlock: old.logBlock, Sequence: tx[old.at].Sequence, ReleaseSequence: tx[pos].Sequence, AfterOffset: next.base}
	j.VerifiedBetween = uint32(old.at - pos - 1)
	if !j.ValidInterval() {
		return f.ErrCorrupt
	}
	if e := l.interval(old.record, uint64(p.Offset/d.block), live, dead); e != nil {
		return e
	}
	slot := -1
	for _, x := range old.names {
		if e := l.ctx.Err(); e != nil {
			return e
		}
		target, ok := want[x.number]
		if !ok || old.data[x.at+7] != 2 || remaining[x.number] || occupied[x.name] {
			continue
		}
		proof, e := l.released(target, x.number, num, pos, live, dead)
		if e != nil {
			if isolated(e) {
				continue
			}
			return e
		}
		if slot < 0 {
			if e = l.room(); e != nil {
				return e
			}
			slot = len(l.report.Pages)
			l.report.Pages = append(l.report.Pages, f.DirectoryPage{Span: f.Span{Offset: old.base, Length: d.block}, Owner: p.Owner, Generation: p.Generation, Kind: "journal", State: "active", Checksum: "passed", Journal: j})
		}
		n := len(l.report.Entries)
		if e = l.add(slot, x.at, x.number, 2, x.name, "journal"); e != nil {
			return e
		}
		if len(l.report.Entries) != n+1 {
			return f.ErrCorrupt
		}
		l.report.Entries[n].Release = proof
		delete(want, x.number)
	}
	return nil
}

// A later journal update to a shared inode table or bitmap can concern
// a neighbour. Check only this child's slot and allocation bit in every
// newer copy. Endpoint equality alone would miss an intervening reuse.
func (l *directoryLog) unchangedRelease(after inode, pos int) error {
	d, h := l.d, l.reader.h
	no := int64(after.num) - 1
	gi, idx := no/d.ipg, no%d.ipg
	g := d.groupsData[gi]
	table := uint64(g.table + idx*d.inodeSize/d.block)
	off := idx * d.inodeSize % d.block
	imap := uint64(g.inodeMap)
	if h.blocked(table, pos) || h.blocked(imap, pos) {
		return f.ErrGap
	}
	for _, c := range h.byBlock[table] {
		if c.order >= pos {
			break
		}
		raw, _, _, e := l.exact(table, h.stamp(c.order).Order)
		if e != nil {
			return e
		}
		if !bytes.Equal(raw[off:off+d.inodeSize], after.bytes) {
			return f.ErrCorrupt
		}
	}
	for _, c := range h.byBlock[imap] {
		if c.order >= pos {
			break
		}
		bits, e := l.reader.bitmap(l.ctx, gi, h.stamp(c.order).Order, true)
		if e != nil {
			return e
		}
		if bits[idx/8]&(1<<uint(idx%8)) != 0 {
			return f.ErrCorrupt
		}
	}
	return nil
}

func (l *directoryLog) released(root int, no, parent uint32, pos int, live, dead uint64) (*f.DirectoryRelease, error) {
	p := l.report.Pages[root]
	d, h := l.d, l.reader.h
	block := uint64(p.Offset / d.block)
	barrier, revoked := h.revoked[block]
	changes := h.byBlock[block]
	if !revoked || barrier != pos || len(changes) == 0 || h.stamp(changes[0].order).Order != live {
		return nil, f.ErrGap
	}
	before, e := l.record(no, live, false)
	if e != nil {
		return nil, e
	}
	after, e := l.record(no, dead, true)
	if e != nil {
		return nil, e
	}
	local, used, e := l.inode(no)
	if e != nil {
		return nil, e
	}
	if used || local.kind != modeDir || inodeText(local.gen) != p.Generation || !identity(before).matches(after) || !bytes.Equal(local.bytes, after.bytes) || !l.mapsRoot(before, block) {
		return nil, f.ErrCorrupt
	}
	if e = l.interval(before, block, live, dead); e != nil {
		return nil, e
	}
	if e = l.unchangedRelease(after, pos); e != nil {
		return nil, e
	}
	// A revoked copy is not replayed. Only compare its checked dot entries
	// to today's released root, under the same inode lifetime.
	old, _, _, e := l.exact(block, live)
	if e != nil {
		return nil, e
	}
	id, up, ok := l.dots(old)
	if !ok || id != no || up != parent {
		return nil, f.ErrCorrupt
	}
	if before.flags&0x1000 != 0 {
		if p.Kind != "index-root" || int(u16(old, 16)) != len(old)-12 || !directoryIndex(old, before.seed, true) {
			return nil, f.ErrCorrupt
		}
	} else if p.Kind != "root" || !checkedLeaf(old, before.seed) || l.rows(old[:len(old)-12], -1) != nil {
		return nil, f.ErrCorrupt
	}
	return &f.DirectoryRelease{RootPage: root, BeforeRecord: before.loc, AfterRecord: after.loc}, nil
}
