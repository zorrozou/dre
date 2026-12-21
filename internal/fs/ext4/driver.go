package ext4

import (
	"context"
	"fmt"
	"slices"
	"strconv"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

var _ f.Driver = Driver{}

func (Driver) Open(ctx context.Context, v f.Volume, p f.Probe) (f.Scanner, error) {
	m, e := v.Single()
	if e != nil {
		return nil, e
	}
	d, e := openDisk(ctx, m, p)
	if e != nil {
		return nil, e
	}
	s := &scanner{d: d, vol: v, directories: make(map[uint64]dirLocation), links: make(map[uint32][]f.Link)}
	if e = s.names(ctx); e != nil {
		return nil, e
	}
	return s, nil
}

func (s *scanner) file(ctx context.Context, in inode, active bool) (f.Object, error) {
	var o f.Object
	if active {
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
		if active && link.Visibility == f.Visible || !active && link.Visibility == f.Deleted {
			o.Links = append(o.Links, link)
		}
	}
	reason := fmt.Sprintf("inode %d at member offset %d, links %d, deletion time %d", in.num, in.loc, in.links, in.dtime)
	o.Evidence = []f.Finding{{Check: "inode allocation", Result: o.Status, Reason: reason}}
	if s.d.metadata {
		o.Evidence = append(o.Evidence, f.Finding{Check: "metadata CRC32C", Result: "passed", Reason: "superblock, group descriptor, inode bitmap and inode"})
	}
	if in.deleted {
		o.Evidence = append(o.Evidence, f.Finding{Check: "historical ownership", Result: "unknown", Reason: "free blocks can have been modified after deletion"})
	}
	if in.deleted && in.size == 0 {
		if restored, e := s.restore(ctx, in, &o); e != nil {
			return o, e
		} else if restored {
			return o, nil
		}
		o.Unresolved = "zero-length deletion record does not establish the original size"
		o.Evidence = append(o.Evidence, f.Finding{Check: "original length", Result: "unknown", Reason: "deleted inode length is zero and may have been truncated"})
	}
	runs, e := s.d.mapping(ctx, in)
	if e != nil {
		return o, e
	}
	o.Runs = runs
	return o, nil
}

// Next consumes the table in small contiguous reads. The cursor counts inode
// slots already examined, including unreadable slots with recorded issues.
func (s *scanner) Next(ctx context.Context, cursor uint64, limit int) (f.Batch, error) {
	var batch f.Batch
	d := s.d
	if cursor > uint64(d.inodes) || limit < 1 {
		return batch, f.ErrRange
	}
	if cursor == 0 {
		batch.Issues = append(batch.Issues, s.issues...)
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
			o, e := s.file(ctx, in, used)
			if e != nil {
				if !isolated(e) {
					return batch, e
				}
				issue(n, e.Error())
				continue
			}
			batch.Objects = append(batch.Objects, o)
		}
	}
	batch.Done = pos >= d.inodes
	batch.Next = uint64(pos)
	return batch, nil
}

func (Driver) Features() f.Features { return f.Features{Live: true, Deleted: true} }
