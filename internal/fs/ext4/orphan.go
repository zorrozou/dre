package ext4

import (
	"context"
	"fmt"
	"slices"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

const (
	orphanTailMagic = 0x0b10ca04
	maxOrphanBlocks = 512
	maxOrphans      = 65536
)

type orphanSource struct {
	reason   string
	conflict string
}

// A list describes allocated inodes, some of which may only be undergoing
// truncation. Never sample i_dtime as a clock on a legacy list.
func (s *scanner) orphanList(ctx context.Context) (map[uint32]orphanSource, error) {
	d := s.d
	out := make(map[uint32]orphanSource)
	seen := make(map[uint32]bool)
	read := func(n uint32) (inode, error) {
		if e := ctx.Err(); e != nil {
			return inode{}, e
		}
		i := int64(n) - 1
		if i < d.firstInode-1 || i >= d.inodes {
			return inode{}, f.ErrCorrupt
		}
		used, e := d.allocation(ctx, i/d.ipg, i%d.ipg, true)
		if e != nil {
			return inode{}, e
		}
		if !used {
			return inode{}, fmt.Errorf("%w: orphan list references free inode %d", f.ErrCorrupt, n)
		}
		in, e := d.inodeAt(ctx, i+1)
		if e == nil && in.kind != modeFile && in.kind != modeDir {
			in, e = d.checkedInode(in)
		}
		return in, e
	}
	add := func(n uint32, source string, legacy bool) (uint32, error) {
		if len(seen) >= maxOrphans {
			return 0, f.ErrBudget
		}
		if seen[n] || slices.Contains(d.reserved, n) {
			return 0, fmt.Errorf("%w: duplicate, cyclic or reserved orphan %d", f.ErrCorrupt, n)
		}
		seen[n] = true
		in, e := read(n)
		if e != nil {
			return 0, e
		}
		if !legacy && in.dtime != 0 {
			return 0, fmt.Errorf("%w: orphan file entry with legacy pointer or deletion time", f.ErrCorrupt)
		}
		if in.links == 0 && in.kind == modeFile {
			for _, l := range s.links[n] {
				if l.Visibility == f.Visible {
					return 0, fmt.Errorf("%w: orphan %d still visible", f.ErrCorrupt, n)
				}
			}
			if in.flags&(eaInodeFlag|encryptedFlag|0x4) != 0 {
				return 0, fmt.Errorf("%w: unsupported orphan flags", f.ErrCorrupt)
			}
			out[n] = orphanSource{reason: source}
		}
		return in.dtime, nil
	}
	for n := d.lastOrphan; n != 0; {
		next, e := add(n, fmt.Sprintf("s_last_orphan chain, position %d", len(seen)), true)
		if e != nil {
			return nil, e
		}
		n = next
	}
	if !d.orphanPresent {
		return out, nil
	}
	in, e := read(d.orphanFile)
	if e != nil {
		return nil, e
	}
	if in.kind != modeFile || in.links != 1 || in.dtime != 0 || in.flags&inlineFlag != 0 || in.size <= 0 || in.size%d.block != 0 || in.size/d.block > maxOrphanBlocks {
		return nil, fmt.Errorf("%w: orphan file geometry", f.ErrCorrupt)
	}
	runs, e := d.mapping(ctx, in)
	if e != nil {
		return nil, e
	}
	pages := make(map[int64]bool)
	for _, r := range runs {
		if r.State != f.Data || r.Physical%d.block != 0 || r.Length%d.block != 0 {
			return nil, fmt.Errorf("%w: incomplete orphan file", f.ErrGap)
		}
		for j := int64(0); j < r.Length; j += d.block {
			pos := r.Physical + j
			block := pos / d.block
			if pages[block] {
				return nil, fmt.Errorf("%w: aliased orphan file page", f.ErrCorrupt)
			}
			pages[block] = true
			b, e := d.read(ctx, pos, d.block)
			if e != nil {
				return nil, e
			}
			if e = d.checkOrphanPage(in, block, b); e != nil {
				return nil, e
			}
			for offset := 0; offset < len(b)-8; offset += 4 {
				n := u32(b, offset)
				if n == 0 {
					continue
				}
				if _, e := add(n, orphanLocation(in.num, block, offset), false); e != nil {
					return nil, e
				}
			}
		}
	}
	return out, nil
}

func orphanLocation(n uint32, b int64, offset int) string {
	return fmt.Sprintf("orphan_file inode %d, block %d, byte %d", n, b, offset)
}

// The checksum uses the filesystem block number, even when reading a
// retained copy from a journal at a different physical address.
func (d *disk) checkOrphanPage(in inode, block int64, b []byte) error {
	if int64(len(b)) != d.block || len(b) < 8 || u32(b, len(b)-8) != orphanTailMagic {
		return fmt.Errorf("%w: orphan file tail magic", f.ErrCorrupt)
	}
	if d.metadata {
		seed := numbered(numbered(in.seed, uint32(block)), uint32(block>>32))
		if rawCRC(seed, b[:len(b)-8]) != u32(b, len(b)-4) {
			return fmt.Errorf("%w: orphan file block %d checksum", f.ErrCorrupt, block)
		}
	}
	return nil
}

func (s *scanner) prepareOrphans(ctx context.Context) error {
	if s.d.lastOrphan == 0 && !s.d.orphanPresent {
		return nil
	}
	entries, e := s.orphanList(ctx)
	if e == nil && len(entries) > 0 {
		e = s.checkOwners(ctx, entries)
	}
	if e != nil {
		if !isolated(e) {
			return e
		}
		s.issue(s.d.orphanFile, "orphan recovery withheld: "+e.Error())
		return nil
	}
	s.orphans = entries
	return nil
}
