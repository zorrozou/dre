package ext4

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/names"
)

type directory struct {
	parent uint32
	num    uint32
	path   names.Path
	depth  int
}

func validName(name string) bool { return !strings.ContainsAny(name, "/\\:\x00") }

type scanner struct {
	inspectInline      func(directory, inode, []f.Span) error
	scanAllocated      bool
	retainedJournal    bool
	leafEvidence       bool
	tableJournal       []f.Run
	backup             string
	descriptorEvidence string
	withhold           bool
	methods            methodSet
	orphans            map[uint32]orphanSource
	history            *history
	inlineDirs         map[uint64][]inlineDir
	directories        map[uint64]dirLocation
	d                  *disk
	vol                f.Volume
	links              map[uint32][]f.Link
	issues             []f.Finding
	entries            int
	nameBytes          int
}

func note(id uint32, why string) f.Finding {
	return f.Finding{Check: "ext inode", Result: "unknown", Reason: fmt.Sprintf("inode %d: %s", id, why)}
}
func (s *scanner) issue(id uint32, why string) {
	if len(s.issues) < 96 {
		s.issues = append(s.issues, note(id, why))
	}
}

func (d *disk) entry(b []byte) (uint32, int, string, bool) {
	if len(b) < 8 {
		return 0, 0, "", false
	}
	n := int(u16(b, 4))
	if d.block == 65536 && (n == 0xffff || n == 0) {
		n = 65536
	}
	nameLen := int(b[6])
	if !d.filetype {
		nameLen = int(u16(b, 6))
	}
	if nameLen > 255 || n < 8+nameLen || n > len(b) || n%4 != 0 || d.filetype && b[7] > 7 {
		return 0, 0, "", false
	}
	name := string(b[8 : 8+nameLen])
	return u32(b, 0), n, name, true
}

// collect records actual links separately from slack strings. A stale name
// has no target generation and is never sufficient for directory authority.
func (s *scanner) collect(parent directory, b []byte, queue *[]directory) error {
	add := func(ino uint32, name string, stale bool, fileType byte) error {
		if ino == 0 || int64(ino) > s.d.inodes {
			return nil
		}
		full, ok := parent.path.Child(name)
		if !ok {
			return nil
		}
		if parent.depth >= 128 {
			return f.ErrBudget
		}
		if !stale && (fileType == 2 || fileType == 0) {
			if len(*queue) >= 1<<16 {
				return f.ErrBudget
			}
			*queue = append(*queue, directory{parent: parent.num, num: ino, path: full, depth: parent.depth + 1})
		}
		s.nameBytes += full.Cost() + 128
		if s.nameBytes > 128<<20 || len(s.links[ino]) >= 1024 || s.entries >= 1<<19 {
			return f.ErrBudget
		}
		status, reason := f.Visible, "linked through the active directory tree"
		if stale {
			status = f.Deleted
			reason = "directory slack, child generation not stored"
		}
		s.links[ino] = append(s.links[ino], f.Named(f.Link{Parent: strconv.FormatUint(uint64(parent.num), 10), Proven: !stale, Visibility: status, Reason: reason}, full))
		s.entries++
		return nil
	}
	for i := 0; i < len(b); {
		id, rec, name, ok := s.d.entry(b[i:])
		if !ok {
			return f.ErrCorrupt
		}
		kind := byte(0)
		if s.d.filetype {
			kind = b[i+7]
		}
		if e := add(id, name, false, kind); e != nil {
			return e
		}
		// Search only the padding after the active record. All candidates must
		// start at an aligned offset and fit inside that record.
		for j := i + ((8 + len(name) + 3) &^ 3); j+8 <= i+rec; j += 4 {
			prev, _, old, yes := s.d.entry(b[j : i+rec])
			if yes && prev > 0 && old != "" {
				if e := add(prev, old, true, b[j+7]); e != nil {
					return e
				}
			}
		}
		i += rec
	}
	return nil
}
func (s *scanner) readDirectory(ctx context.Context, parent directory, in inode, queue *[]directory) error {
	if in.flags&encryptedFlag != 0 {
		return f.ErrGap
	}
	if in.flags&inlineFlag != 0 {
		parts, e := s.d.inlineAreas(parent, in)
		if e != nil {
			return e
		}
		if s.inspectInline != nil {
			if e = s.inspectInline(parent, in, parts); e != nil {
				return e
			}
		} else {
			s.rememberInline(parent, in)
		}
		for _, a := range parts {
			if e = s.collect(parent, in.bytes[a.Offset:a.End()], queue); e != nil {
				return e
			}
		}
		return nil
	}
	if in.size <= 0 || in.size%s.d.block != 0 || in.size > 256<<20 {
		return f.ErrRange
	}
	runs, e := s.d.mapping(ctx, in)
	if e != nil {
		return e
	}
	aliased := false
	role := unindexed
	if in.flags&0x1000 != 0 {
		role = indexUnverified
	}
	for _, r := range runs {
		if r.State == f.Data {
			for off := int64(0); off+s.d.block <= r.Length; off += s.d.block {
				if len(s.directories) > 1<<19 {
					return f.ErrBudget
				}
				block := uint64((r.Physical + off) / s.d.block)
				if _, exists := s.directories[block]; exists && role == indexUnverified {
					aliased = true
					continue
				}
				s.directories[block] = dirLocation{dir: parent, seed: in.seed, index: role}
			}
		}
	}
	if aliased {
		s.issue(in.num, "overlapping indexed directory blocks")
		return nil
	}
	view, e := s.vol.Map("directory", in.size, runs)
	if e != nil {
		return e
	}
	var roles []indexRole
	for off := int64(0); off < in.size; off += s.d.block {
		if roles != nil && roles[off/s.d.block] == indexNode {
			continue
		}
		b, ok, e := f.Exact(ctx, view, off, s.d.block)
		if e != nil {
			return e
		}
		if !ok {
			s.issue(in.num, "directory block missing")
			if off == 0 && in.flags&0x1000 != 0 {
				return nil
			}
			continue
		}
		if off == 0 && in.flags&0x1000 != 0 {
			roles, e = s.d.indexLayout(b, in, parent.parent, func(id uint32) ([]byte, error) {
				node, ok, e := f.Exact(ctx, view, int64(id)*s.d.block, s.d.block)
				if e != nil {
					return nil, e
				}
				if !ok {
					return nil, f.ErrGap
				}
				return node, nil
			})
			if e != nil {
				if !isolated(e) {
					return e
				}
				s.issue(in.num, "invalid or incomplete directory index")
				return nil
			}
			s.markIndex(runs, roles)
			continue
		}
		if s.d.metadata {
			tail := b[len(b)-12:]
			if !dirTail(b) {
				s.issue(in.num, "no directory checksum trailer")
				continue
			}
			b = b[:len(b)-12]
			if rawCRC(in.seed, b) != u32(tail, 8) {
				s.issue(in.num, "directory checksum mismatch")
				continue
			}
		}
		if roles != nil {
			v := &dirSurvey{d: s.d}
			_, _, root := v.dots(b)
			if root || v.rows(b, -1) != nil {
				s.issue(in.num, "damaged indexed leaf")
				continue
			}
		}
		if e = s.collect(parent, b, queue); e != nil {
			if !isolated(e) {
				return e
			}
			s.issue(in.num, "damaged directory row")
		}
	}
	return nil
}
func (s *scanner) names(ctx context.Context) error {
	queue := []directory{{num: 2, parent: 2}}
	seen := make(map[uint32]bool)
	for i := 0; i < len(queue); i++ {
		if e := ctx.Err(); e != nil {
			return e
		}
		item := queue[i]
		if seen[item.num] {
			continue
		}
		seen[item.num] = true
		n := int64(item.num)
		live, e := s.d.allocation(ctx, (n-1)/s.d.ipg, (n-1)%s.d.ipg, true)
		if e != nil && !isolated(e) {
			return e
		}
		if e != nil || !live {
			s.issue(item.num, "directory allocation unknown")
			continue
		}
		in, e := s.d.inodeAt(ctx, n)
		if e != nil {
			if !isolated(e) {
				return e
			}
			s.issue(item.num, "directory inode unavailable")
			continue
		}
		if in.kind != modeDir || in.links == 0 || in.dtime != 0 {
			continue
		}
		if e = s.readDirectory(ctx, item, in, &queue); e != nil {
			if !isolated(e) {
				return e
			}
			s.issue(item.num, "directory mapping unavailable")
		}
	}
	s.d.directoryBlocks = s.directories
	return nil
}
