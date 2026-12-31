package ext4

import (
	"context"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/names"
)

var _ f.DirectoryHistorian = Driver{}
var _ f.DirectoryFileHistorian = Driver{}

type dirOwner struct {
	num, gen, seed uint32
}
type dirSurvey struct {
	folders bool
	d       *disk
	ctx     context.Context
	opts    f.DirectoryOptions
	report  f.DirectoryReport
	owners  map[uint32]dirOwner
	pages   map[int64]bool
	pending []int64
	cache   map[uint32]dirTarget
}
type dirTarget struct {
	state string
	kind  uint16
}

func inodeText(n uint32) string { return strconv.FormatUint(uint64(n), 10) }

func (cfg Driver) InspectDirectories(ctx context.Context, vol f.Volume, probe f.Probe, opts f.DirectoryOptions) (f.DirectoryReport, error) {
	return cfg.inspectDirectories(ctx, vol, probe, opts, false, false, false)
}

func (cfg Driver) InspectDirectoryHistory(ctx context.Context, vol f.Volume, probe f.Probe, opts f.DirectoryOptions) (f.DirectoryReport, error) {
	return cfg.inspectDirectories(ctx, vol, probe, opts, true, false, false)
}

func (cfg Driver) InspectDirectoryParents(ctx context.Context, vol f.Volume, probe f.Probe, opts f.DirectoryOptions, history bool) (f.DirectoryReport, error) {
	if opts.IncludeLive {
		return f.DirectoryReport{}, f.ErrRange
	}
	return cfg.inspectDirectories(ctx, vol, probe, opts, history, true, false)
}

func (cfg Driver) InspectDirectoryFileHistory(ctx context.Context, vol f.Volume, probe f.Probe, opts f.DirectoryOptions, folders bool) (f.DirectoryReport, error) {
	if folders && opts.IncludeLive {
		return f.DirectoryReport{}, f.ErrRange
	}
	return cfg.inspectDirectories(ctx, vol, probe, opts, true, folders, true)
}

func (cfg Driver) inspectDirectories(ctx context.Context, vol f.Volume, probe f.Probe, opts f.DirectoryOptions, withHistory, folders, files bool) (f.DirectoryReport, error) {
	r := f.DirectoryReport{Driver: cfg.Spec(), Probe: probe, Volume: probe.VolumeID, BlockSize: probe.BlockSize, Status: "completed"}
	if opts.Limit < 1 || opts.Limit > 32768 || len(vol.Members()) != 1 {
		return r, f.ErrRange
	}
	member, e := dataMember(vol)
	if e != nil {
		return r, e
	}
	d, e := openDisk(ctx, member, probe)
	if e != nil {
		return r, e
	}
	s := &dirSurvey{folders: folders, d: d, ctx: ctx, report: r, opts: opts, owners: map[uint32]dirOwner{}, pages: map[int64]bool{}, cache: map[uint32]dirTarget{}}
	// Without all descriptor ranges there is no basis to exclude metadata
	// from a scan of free blocks. A partial inventory is safer than guessing.
	for i, g := range d.groupsData {
		if g.invalid {
			s.issue("unverified group descriptor %d; directory inspection withheld", i)
			return s.report, nil
		}
	}
	if !d.inspectionTables() {
		s.issue("overlapping or invalid ext4 metadata ranges")
		return s.report, nil
	}
	issues, e := d.reserveSystems(ctx)
	if e != nil {
		return r, e
	}
	if len(issues) != 0 {
		s.issue("incomplete system file reservation; directory inspection withheld")
		return s.report, nil
	}
	if e = s.active(vol); e != nil {
		return r, e
	}
	if e = s.free(); e != nil {
		return r, e
	}
	if e = s.leaves(); e != nil {
		return r, e
	}
	if withHistory {
		if e = s.inspectHistory(vol, files); e != nil {
			return r, e
		}
	}
	return s.report, nil
}

func (s *dirSurvey) issue(format string, args ...any) {
	s.report.Status = "partial"
	if len(s.report.Issues) < 96 {
		s.report.Issues = append(s.report.Issues, f.Finding{Check: "directory evidence", Result: "incomplete", Reason: fmt.Sprintf(format, args...)})
	}
}

func (s *dirSurvey) inode(no uint32) (inode, bool, error) {
	if no == 0 || int64(no) > s.d.inodes || s.d.systemInode(no) {
		return inode{}, false, f.ErrRange
	}
	used, e := s.d.allocation(s.ctx, int64(no-1)/s.d.ipg, int64(no-1)%s.d.ipg, true)
	if e != nil {
		return inode{}, false, e
	}
	in, e := s.d.inodeAt(s.ctx, int64(no))
	if e != nil {
		return inode{}, false, e
	}
	if in.kind != modeDir && in.kind != modeFile || in.flags&(eaInodeFlag|encryptedFlag) != 0 {
		return inode{}, false, nil
	}
	if used && (in.links == 0 || in.dtime != 0) || !used && (in.links != 0 || in.dtime == 0) {
		return inode{}, false, nil
	}
	return in, used, nil
}

func (s *dirSurvey) target(no uint32) (dirTarget, error) {
	if t, ok := s.cache[no]; ok {
		return t, nil
	}
	in, used, e := s.inode(no)
	if e != nil && !isolated(e) {
		return dirTarget{}, e
	}
	var t dirTarget
	if e == nil && in.kind != 0 {
		t.kind = in.kind
		t.state = "deleted"
		if used {
			t.state = "allocated"
		}
	} else if e != nil && no != 0 && int64(no) <= s.d.inodes && !s.d.systemInode(no) {
		s.issue("unavailable directory target inode %d", no)
	}
	if len(s.cache) >= 65536 {
		clear(s.cache)
	}
	s.cache[no] = t
	return t, nil
}

func (s *dirSurvey) room() error {
	if len(s.report.Pages)+len(s.report.Entries) >= s.opts.Limit {
		return f.ErrBudget
	}
	return s.ctx.Err()
}

// Keep the raw name even when the display component needs substitution.
// All names, including currently visible rows, are evidence only.
func (s *dirSurvey) add(page, j int, no uint32, kind byte, raw, where string) error {
	if no == 0 || int64(no) > s.d.inodes || s.d.systemInode(no) || raw == "" || raw == "." || raw == ".." || kind > 2 {
		return nil
	}
	name, ok := (names.Path{}).Child(raw)
	if !ok {
		return nil
	}
	t, e := s.target(no)
	if e != nil {
		return e
	}
	parent := s.folders && where == "row" && t.kind == modeDir && page >= 0 && page < len(s.report.Pages) && s.report.Pages[page].State == "active" && s.report.Pages[page].Journal == nil
	if t.state == "" || t.state == "allocated" && !s.opts.IncludeLive && !parent || kind == 1 && t.kind != modeFile || kind == 2 && t.kind != modeDir {
		s.report.Suppressed++
		return nil
	}
	if e = s.room(); e != nil {
		return e
	}
	typ := "file"
	if t.kind == modeDir {
		typ = "directory"
	}
	s.report.Entries = append(s.report.Entries, f.DirectoryEntry{
		Page: page, Offset: s.report.Pages[page].Offset + int64(j), Object: inodeText(no), Kind: typ, Evidence: where, Target: t.state,
		NameHex: hex.EncodeToString([]byte(raw)), Display: name.String(),
	})
	return nil
}

// ext4 directory checksum tails deliberately resemble zero-inode records.
// The 12-byte leaf tail itself is excluded from the checksum.
func dirTail(p []byte) bool {
	if len(p) < 12 {
		return false
	}
	t := p[len(p)-12:]
	return u32(t, 0) == 0 && u16(t, 4) == 12 && t[6] == 0 && t[7] == 0xde
}

func checkedLeaf(p []byte, seed uint32) bool {
	return dirTail(p) && rawCRC(seed, p[:len(p)-12]) == u32(p, len(p)-4)
}

func directoryIndex(b []byte, seed uint32, metadata bool) bool {
	if len(b) < 64 || u32(b, 24) != 0 || b[28] > 6 || b[29] != 8 || b[30] > 2 || b[31] != 0 {
		return false
	}
	maxEntry := (len(b) - 32) / 8
	if metadata {
		maxEntry--
	}
	count := int(u16(b, 34))
	if int(u16(b, 32)) != maxEntry || count == 0 || count > maxEntry {
		return false
	}
	var last uint32
	for i := 0; i < count; i++ {
		off := 32 + 8*i
		if u32(b, off+4)&0x0fffffff == 0 {
			return false
		}
		if i > 0 {
			hash := u32(b, off)
			if hash < last {
				return false
			}
			last = hash
		}
	}
	if !metadata {
		return true
	}
	// A converted directory can retain bytes of a former directory tail.
	// Include the stored reserved field. Zero only the checksum itself.
	return indexChecksum(b, 32+count*8, seed)
}

func (s *dirSurvey) dots(b []byte) (uint32, uint32, bool) {
	if len(b) < 24 || b[8] != '.' || b[20] != '.' || b[21] != '.' {
		return 0, 0, false
	}
	id, n, a, ok := s.d.entry(b)
	if !ok || id == 0 || n != 12 || a != "." || int64(id) > s.d.inodes || s.d.filetype && b[7] != 2 {
		return 0, 0, false
	}
	parent, _, name, ok := s.d.entry(b[n:])
	if !ok || name != ".." || parent == 0 || int64(parent) > s.d.inodes || s.d.filetype && b[19] != 2 {
		return 0, 0, false
	}
	return id, parent, true
}

// Require the outer row lengths to cover the page before trusting any
// of its rows. A stale embedded record must fit inside one row's slack.
func (s *dirSurvey) rows(b []byte, page int) error {
	for at := 0; at < len(b); {
		id, n, name, ok := s.d.entry(b[at:])
		if !ok || int64(id) > s.d.inodes || id != 0 && name == "" {
			return f.ErrCorrupt
		}
		at += n
	}
	if page < 0 {
		return nil
	}
	kind := func(at int) byte {
		if s.d.filetype {
			return b[at+7]
		}
		return 0
	}
	for i := 0; i < len(b); {
		id, n, name, _ := s.d.entry(b[i:])
		if e := s.add(page, i, id, kind(i), name, "row"); e != nil {
			return e
		}
		for j := i + ((8 + len(name) + 3) &^ 3); j+8 <= i+n; j += 4 {
			old, _, prior, ok := s.d.entry(b[j : i+n])
			if ok && old > 0 && prior != "" {
				if e := s.add(page, j, old, kind(j), prior, "slack"); e != nil {
					return e
				}
			}
		}
		i += n
	}
	return nil
}

func (s *dirSurvey) page(block int64, p []byte, owner dirOwner, parent uint32, role, state string) error {
	if s.pages[block] {
		return f.ErrCorrupt
	}
	if e := s.room(); e != nil {
		return e
	}
	node := f.DirectoryPage{Span: f.Span{Offset: block * s.d.block, Length: s.d.block}, Owner: inodeText(owner.num), Generation: inodeText(owner.gen), Kind: role, State: state, Checksum: "unavailable"}
	if parent != 0 {
		node.Parent = inodeText(parent)
	}
	if s.d.metadata {
		node.Checksum = "passed"
	}
	if role != "index-root" {
		if s.d.metadata {
			p = p[:len(p)-12]
		}
		if err := s.rows(p, -1); err != nil {
			s.issue("malformed directory entries at block %d", block)
			return nil
		}
	}
	s.pages[block] = true
	index := len(s.report.Pages)
	s.report.Pages = append(s.report.Pages, node)
	if role == "index-root" {
		return nil
	}
	return s.rows(p, index)
}

func (s *dirSurvey) acceptRoot(no int64, b []byte, in inode, parent uint32, active bool) error {
	state := "released"
	if active {
		state = "active"
	}
	kind := "root"
	if int(u16(b, 16)) == len(b)-12 && u32(b, 24) == 0 && b[29] == 8 {
		if !directoryIndex(b, in.seed, s.d.metadata) || active && !s.d.validIndexRoot(b, in, parent) {
			s.issue("invalid directory index at block %d", no)
			return nil
		}
		kind = "index-root"
	} else if s.d.metadata && !checkedLeaf(b, in.seed) {
		s.issue("directory root checksum mismatch at block %d", no)
		return nil
	}
	if in.num == parent && in.num != 2 || s.d.systemInode(parent) {
		s.issue("invalid parent for directory inode %d", in.num)
		return nil
	}
	owner := dirOwner{in.num, in.gen, in.seed}
	if e := s.page(no, b, owner, parent, kind, state); e != nil {
		return e
	}
	if !active && s.pages[no] && s.d.metadata {
		if _, ok := s.owners[in.num]; ok {
			s.issue("multiple directory roots for inode %d", in.num)
		}
		s.owners[in.num] = owner
	}
	return nil
}

func (s *dirSurvey) active(vol f.Volume) error {
	// Use the ordinary mapped directory traversal. This also reserves its
	// blocks for the free-space pass. Never treat a slack name as a live link.
	scan := scanner{inspectInline: s.inlinePage, d: s.d, vol: vol, directories: map[uint64]dirLocation{}, links: map[uint32][]f.Link{}}
	if e := scan.names(s.ctx); e != nil {
		return e
	}
	for _, issue := range scan.issues {
		s.issue("%s", issue.Reason)
	}
	blocks := make([]int64, 0, len(scan.directories))
	for k := range scan.directories {
		blocks = append(blocks, int64(k))
	}
	sort.Slice(blocks, func(i, j int) bool { return blocks[i] < blocks[j] })
	for _, n := range blocks {
		if e := s.ctx.Err(); e != nil {
			return e
		}
		loc := scan.directories[uint64(n)]
		if loc.index == indexUnverified || loc.index == indexNode {
			continue
		}
		in, used, e := s.inode(loc.dir.num)
		if e != nil && !isolated(e) {
			return e
		}
		if e != nil || !used || in.kind != modeDir || in.seed != loc.seed || s.d.reservedFor(n, in.num) {
			s.issue("unavailable active directory owner at block %d", n)
			continue
		}
		b, e := s.d.read(s.ctx, n*s.d.block, s.d.block)
		if e != nil {
			if !isolated(e) {
				return e
			}
			s.issue("unavailable active directory page %d", n)
			continue
		}
		if id, parent, ok := s.dots(b); ok {
			if loc.index == indexLeaf {
				s.issue("unexpected root in indexed leaf at block %d", n)
				continue
			}
			if id != in.num || parent != loc.dir.parent {
				s.issue("active directory references conflict at block %d", n)
				continue
			}
			if e = s.acceptRoot(n, b, in, parent, true); e != nil {
				return e
			}
			continue
		}
		if s.d.metadata && !checkedLeaf(b, in.seed) {
			s.issue("active leaf checksum mismatch at block %d", n)
			continue
		}
		if e = s.page(n, b, dirOwner{in.num, in.gen, in.seed}, 0, "leaf", "active"); e != nil {
			return e
		}
	}
	return nil
}

func (s *dirSurvey) inspectBlock(n int64, b []byte) error {
	s.report.Scanned++
	id, parent, ok := s.dots(b)
	if !ok {
		// Stash only offsets. A marker by itself is never a directory page.
		if s.d.metadata && dirTail(b) && s.rows(b[:len(b)-12], -1) == nil {
			if len(s.pending) >= s.opts.Limit {
				return f.ErrBudget
			}
			s.pending = append(s.pending, n)
		}
		return nil
	}
	if id == 2 || s.d.systemInode(id) {
		return nil
	}
	in, used, e := s.inode(id)
	if e != nil && !isolated(e) {
		return e
	}
	if e != nil || used || in.kind != modeDir {
		s.issue("released page lacks a matching deleted directory inode at block %d", n)
		return nil
	}
	return s.acceptRoot(n, b, in, parent, false)
}

func (s *dirSurvey) inspectRun(at, end int64) error {
	if at >= end {
		return nil
	}
	d := s.d
	buf, e := d.read(s.ctx, at*d.block, (end-at)*d.block)
	if e != nil {
		if !isolated(e) {
			return e
		}
		if end == at+1 {
			s.report.Unreadable++
			s.issue("unreadable free block %d", at)
			return nil
		}
		mid := at + (end-at)/2
		if e = s.inspectRun(at, mid); e != nil {
			return e
		}
		return s.inspectRun(mid, end)
	}
	for offset := int64(0); offset < int64(len(buf)); offset += d.block {
		if e = s.ctx.Err(); e != nil {
			return e
		}
		if e = s.inspectBlock(at+offset/d.block, buf[offset:offset+d.block]); e != nil {
			return e
		}
	}
	return nil
}

func (s *dirSurvey) free() error {
	d := s.d
	for gid := int64(0); gid < d.groups; gid++ {
		if e := s.ctx.Err(); e != nil {
			return e
		}
		first := d.first + gid*d.bpg
		end := min(d.blocks, first+d.bpg)
		if d.groupsData[gid].flags&2 != 0 {
			// No authoritative allocation bitmap. Do not treat the
			// entire lazy group as a known-free range.
			s.report.Uninitialized += end - first
			continue
		}
		at := max(int64(1), first)
		for n := at; n < end; n++ {
			if n&1023 == 0 {
				if e := s.ctx.Err(); e != nil {
					return e
				}
			}
			used, e := d.blockUsed(s.ctx, n)
			if e != nil {
				if !isolated(e) {
					return e
				}
				s.issue("block allocation unavailable in group %d", gid)
				at = end
				break
			}
			if used || d.metadataBlock(n) {
				if e = s.inspectRun(at, n); e != nil {
					return e
				}
				at = n + 1
			} else if (n+1-at)*d.block >= 1<<20 {
				if e = s.inspectRun(at, n+1); e != nil {
					return e
				}
				at = n + 1
			}
		}
		if e := s.inspectRun(at, end); e != nil {
			return e
		}
	}
	return nil
}

// Free leaves contain no inode number or physical parent pointer. Check
// against *all* observed deleted directory generations, never just the
// first plausible one. Do not attach a page on an ambiguous checksum.
func (s *dirSurvey) leaves() error {
	owners := make([]dirOwner, 0, len(s.owners))
	for _, o := range s.owners {
		owners = append(owners, o)
	}
	sort.Slice(owners, func(i, j int) bool { return owners[i].num < owners[j].num })
	if int64(len(s.pending))*int64(len(owners))*s.d.block > 2<<30 {
		return f.ErrBudget
	}
	for _, n := range s.pending {
		page, e := s.d.read(s.ctx, n*s.d.block, s.d.block)
		if e != nil {
			return e
		}
		var match dirOwner
		found := 0
		for i, o := range owners {
			if i&127 == 0 {
				if e = s.ctx.Err(); e != nil {
					return e
				}
			}
			if checkedLeaf(page, o.seed) {
				match = o
				found++
			}
		}
		if found != 1 {
			s.report.Unmatched++
			s.issue("leaf at block %d has %d matching directory generations", n, found)
			continue
		}
		if e = s.page(n, page, match, 0, "leaf", "released"); e != nil {
			return e
		}
	}
	return nil
}
