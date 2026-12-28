package ext4

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

// Unlike a freed inode, an unlinked open file still owns allocated blocks.
// Cross-check its reservations against other allocated files and directories
// before producing even the first orphan candidate.
func (s *scanner) checkOwners(ctx context.Context, entries map[uint32]orphanSource) error {
	return s.checkReservations(ctx, entries, nil)
}

// A fast commit can remove one bad slot and independently release
// unrelated files. The caller must report exclusions and cannot waive
// a positive conflicting reservation. Orphan scans allow no exclusions.
func (s *scanner) checkReservations(ctx context.Context, entries map[uint32]orphanSource, excluded map[uint32]bool) error {
	d := s.d
	view := d.member.View.Descriptor()
	var records []u.Observation
	mark := func(n uint32, why string) {
		r := entries[n]
		if r.conflict == "" {
			r.conflict = why
			entries[n] = r
		}
	}
	var ranges int
	refs := func(in inode, emit func(f.Span) error) error {
		watch := func(b, count int64) error {
			ranges++
			if ranges > 1<<24 {
				return f.ErrBudget
			}
			if b <= 0 || count <= 0 || count > d.blocks || b > d.blocks-count {
				return f.ErrRange
			}
			return emit(f.Span{Offset: b * d.block, Length: count * d.block})
		}
		acl := int64(u32(in.bytes, 104))
		if d.descSize >= 64 {
			acl |= int64(u16(in.bytes, 118)) << 32
		}
		if acl != 0 {
			if e := watch(acl, 1); e != nil {
				return e
			}
		}
		if in.kind != modeFile && in.kind != modeDir {
			// Long symbolic links can own blocks. Short links live in i_block.
			if in.kind != 0xa000 || u32(in.bytes, 4) <= 60 || in.flags&inlineFlag != 0 {
				return nil
			}
			in.size = int64(u32(in.bytes, 4))
			var e error
			if in, e = d.checkedInode(in); e != nil {
				return e
			}
		}
		runs, e := d.walkMapping(ctx, in, watch, nil)
		if e != nil {
			return e
		}
		for _, r := range runs {
			if r.State == f.Missing {
				return fmt.Errorf("%w: inode %d has an unreadable index", f.ErrGap, in.num)
			}
		}
		return nil
	}
	for _, n := range slices.Sorted(maps.Keys(entries)) {
		in, e := d.inodeAt(ctx, int64(n))
		if e != nil {
			return e
		}
		owner := strconv.FormatUint(uint64(n), 10)
		e = refs(in, func(w f.Span) error {
			if len(records) >= 1<<18 {
				return f.ErrBudget
			}
			records = append(records, u.Observation{Span: w, Kind: u.Used, Source: "orphan", Owner: owner, Confirmed: true})
			return nil
		})
		if e != nil {
			return e
		}
	}
	if len(records) == 0 {
		return nil
	}
	ix, e := u.New(view, records)
	if e != nil {
		return e
	}
	// Inspect pairs of adjacent/overlapping intervals in start order. Keep
	// the interval whose end is furthest, including after a nested overlap.
	var far u.Observation
	for i := range records {
		item, _ := ix.Evidence(i)
		if item.Offset < far.End() {
			for _, owner := range []string{item.Owner, far.Owner} {
				n, _ := strconv.ParseUint(owner, 10, 32)
				mark(uint32(n), "overlap between orphan data or index reservations")
			}
		}
		if item.End() > far.End() {
			far = item
		}
	}
	hits := 0
	for g, group := range d.groupsData {
		if e := ctx.Err(); e != nil {
			return e
		}
		if group.invalid {
			return f.ErrCorrupt
		}
		if group.flags&1 != 0 {
			continue
		}
		base := int64(g) * d.ipg
		if base >= d.inodes {
			break
		}
		// Load and authenticate the inode bitmap before walking set bits.
		if _, e := d.allocation(ctx, int64(g), 0, true); e != nil {
			return e
		}
		bits := d.cache[2*int64(g)+1]
		if int64(len(bits)) != d.ipg/8 {
			return f.ErrCorrupt
		}
		for byteIndex, b := range bits {
			if byteIndex%512 == 0 {
				if e := ctx.Err(); e != nil {
					return e
				}
			}
			for bit := 0; b != 0; bit, b = bit+1, b>>1 {
				if b&1 == 0 {
					continue
				}
				num := base + int64(byteIndex*8+bit) + 1
				if num > d.inodes || num < d.firstInode && num != 2 && uint32(num) != d.journalInode {
					continue
				}
				if _, orphan := entries[uint32(num)]; orphan {
					continue
				}
				in, e := d.inodeAt(ctx, num)
				if e != nil {
					if excluded[uint32(num)] && isolated(e) {
						continue
					}
					return e
				}
				e = refs(in, func(w f.Span) error {
					return ix.Visit(ctx, view, w, func(_ int, r u.Observation) error {
						hits++
						if hits > 1<<20 {
							return f.ErrBudget
						}
						n, _ := strconv.ParseUint(r.Owner, 10, 32)
						mark(uint32(n), fmt.Sprintf("also referenced by allocated inode %d at member offset %d", num, r.Offset))
						return nil
					})
				})
				if e != nil {
					return e
				}
			}
		}
	}
	return nil
}
