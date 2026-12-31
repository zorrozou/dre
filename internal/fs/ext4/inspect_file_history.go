package ext4

import (
	"bytes"
	"strconv"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// A name proof is independent of data recovery. It never opens a file
// extent and does not use the path of a present-day directory to assign
// a historical parent. Limit the first implementation to the latest pair
// of adjacent commits for a checksummed single-block directory.
type fileNameProof struct {
	page  f.DirectoryPage
	entry committedName
	proof f.DirectoryFileRelease
}

func (l *directoryLog) fileHistory(owners map[string]int) error {
	existing := make(map[int64]int)
	for i, p := range l.report.Pages {
		if p.Journal != nil {
			existing[p.Offset] = i
		}
	}
	var candidates []fileNameProof
	counts := make(map[uint32]int)
	for i, p := range l.report.Pages {
		if err := l.ctx.Err(); err != nil {
			return err
		}
		if p.Kind != "root" || p.State != "active" || p.Checksum != "passed" || p.InodeRecord != nil || p.Journal != nil || p.Parent == "" || owners[p.Owner] != 1 {
			continue
		}
		pair, err := l.lastFilePair(i, p)
		if err != nil {
			if !isolated(err) {
				return err
			}
			l.issue("unavailable file-name history for directory inode %s", p.Owner)
			continue
		}
		if len(candidates)+len(pair) > l.opts.Limit {
			return f.ErrBudget
		}
		for _, v := range pair {
			counts[v.entry.number]++
		}
		candidates = append(candidates, pair...)
	}
	for _, v := range candidates {
		if err := l.ctx.Err(); err != nil {
			return err
		}
		x := v.entry
		if counts[x.number] != 1 {
			l.issue("competing historical parents for file inode %d", x.number)
			continue
		}
		slot, found := existing[v.page.Offset]
		if found {
			// Directory and file removals in the same commit share one page.
			p := l.report.Pages[slot]
			if p.Owner != v.page.Owner || p.Generation != v.page.Generation || p.Journal == nil || p.Journal.Index != nil || *p.Journal != *v.page.Journal {
				return f.ErrCorrupt
			}
		} else {
			if err := l.room(); err != nil {
				return err
			}
			slot = len(l.report.Pages)
			existing[v.page.Offset] = slot
			l.report.Pages = append(l.report.Pages, v.page)
		}
		n := len(l.report.Entries)
		if err := l.add(slot, x.at, x.number, 1, x.name, "journal"); err != nil {
			return err
		}
		if len(l.report.Entries) != n+1 || l.report.Entries[n].Target != "deleted" {
			return f.ErrCorrupt
		}
		proof := v.proof
		l.report.Entries[n].FileRelease = &proof
	}
	return nil
}

func (l *directoryLog) lastFilePair(home int, p f.DirectoryPage) ([]fileNameProof, error) {
	h, d := l.reader.h, l.d
	refs := h.byBlock[uint64(p.Offset/d.block)]
	if len(refs) < 2 || refs[1].order != refs[0].order+1 {
		return nil, nil
	}
	id, err := strconv.ParseUint(p.Owner, 10, 32)
	if err != nil {
		return nil, f.ErrCorrupt
	}
	current, used, err := l.inode(uint32(id))
	if err != nil {
		return nil, err
	}
	if !used || current.kind != modeDir || inodeText(current.gen) != p.Generation {
		return nil, f.ErrCorrupt
	}
	if current.size != d.block || current.flags&0x1000 != 0 {
		return nil, nil
	}
	after, err := l.version(p, current, refs[0].order)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(after.record.bytes, current.bytes) {
		return nil, f.ErrCorrupt
	}
	local, err := d.read(l.ctx, p.Offset, d.block)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(after.data, local) {
		return nil, f.ErrCorrupt
	}
	before, err := l.version(p, current, refs[1].order)
	if err != nil {
		return nil, err
	}
	tx := h.index.Transactions
	j := &f.DirectoryJournal{HomePage: home, LogBlock: before.logBlock, Sequence: tx[before.at].Sequence, ReleaseSequence: tx[after.at].Sequence, AfterOffset: after.base}
	if !j.ValidInterval() || j.LogBlock == 0 {
		return nil, f.ErrCorrupt
	}
	page := f.DirectoryPage{Span: f.Span{Offset: before.base, Length: d.block}, Owner: p.Owner, Generation: p.Generation, Kind: "journal", State: "active", Checksum: "passed", Journal: j}
	var out []fileNameProof
	for _, x := range removedFileNames(before, after) {
		if err := l.ctx.Err(); err != nil {
			return nil, err
		}
		proof, err := l.fileTransition(x.number, before.at, after.at)
		if err != nil {
			if !isolated(err) {
				return nil, err
			}
			l.issue("unavailable file-name release for file inode %d", x.number)
			continue
		}
		if proof == nil {
			continue
		}
		out = append(out, fileNameProof{page, x, *proof})
	}
	return out, nil
}

// A hard link or a name/number still present in the later page
// disqualifies this observation, even if a different row was removed.
func removedFileNames(before, after parentVersion) []committedName {
	names := map[string]bool{}
	numbers := map[uint32]int{}
	for _, e := range after.names {
		names[e.name] = true
		numbers[e.number]++
	}
	for _, e := range before.names {
		numbers[e.number]++
	}
	var out []committedName
	for _, e := range before.names {
		if before.data[e.at+7] == 1 && numbers[e.number] == 1 && !names[e.name] {
			out = append(out, e)
		}
	}
	return out
}

func (l *directoryLog) fileTransition(no uint32, old, pos int) (*f.DirectoryFileRelease, error) {
	local, used, e := l.inode(no)
	if e != nil {
		return nil, e
	}
	if used || local.kind != modeFile || local.gen == 0 {
		return nil, nil
	}
	h, d := l.reader.h, l.d
	gi := (int64(no) - 1) / d.ipg
	if old != pos+1 || h.blocked(uint64(local.loc/d.block), old) || h.blocked(uint64(d.groupsData[gi].inodeMap), old) {
		return nil, f.ErrGap
	}
	before, e := l.loggedInode(no, h.stamp(old).Order, false, modeFile)
	if e != nil {
		return nil, e
	}
	after, e := l.loggedInode(no, h.stamp(pos).Order, true, modeFile)
	if e != nil {
		return nil, e
	}
	if !identity(before).matches(after) || !bytes.Equal(after.bytes, local.bytes) {
		return nil, f.ErrCorrupt
	}
	if e = l.unchangedRelease(after, pos); e != nil {
		return nil, e
	}
	return &f.DirectoryFileRelease{BeforeRecord: before.loc, AfterRecord: after.loc, CurrentRecord: local.loc, RecordSize: d.inodeSize, Generation: inodeText(local.gen)}, nil
}
