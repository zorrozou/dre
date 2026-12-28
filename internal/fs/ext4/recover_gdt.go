package ext4

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"sort"

	"github.com/zorrozou/dre/internal/fs/ext4/jbd2"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Only the explicit backup-gdt method builds this layout. The full
// tables are contiguous because decodeSuper already excludes META_BG.
type tableGeometry struct {
	copies   []int64        // only slots with corroborated, checksummed superblocks
	slots    map[int64]bool // all reserved positions, including missing copies
	reserved int64
}

func (t *tableGeometry) span(g geometry) int64 {
	return 1 + (g.groups*g.descSize+g.block-1)/g.block + t.reserved
}

type tableRow struct {
	primary, replica group
	checked          int
	disagreement     bool
}

// Stable locations are distinct from mutable checksums and lazy-init
// flags, which frequently refer to a much older allocation state.
func sameLocations(a, b group) bool {
	return a.blockMap == b.blockMap && a.inodeMap == b.inodeMap && a.table == b.table
}

func (d *disk) tableRows(ctx context.Context, slot int64, rows []tableRow) (string, error) {
	first := (d.first + slot*d.bpg + 1) * d.block
	total := d.groups * d.descSize
	if first < 0 || total > d.blocks*d.block-first {
		return "descriptor table outside volume", nil
	}
	empty := make([]byte, d.descSize)
	for at := int64(0); at < total; at += d.block {
		if e := ctx.Err(); e != nil {
			return "", e
		}
		length := min(d.block, total-at)
		page, whole, e := f.Exact(ctx, d.member.View, first+at, length)
		if e != nil {
			return "", e
		}
		for j := int64(0); j < length; j += d.descSize {
			i := (at + j) / d.descSize
			var b []byte
			if whole {
				b = page[j : j+d.descSize]
			} else {
				// A gap in one row must not hide a conflict in another.
				var ok bool
				b, ok, e = f.Exact(ctx, d.member.View, first+at+j, d.descSize)
				if e != nil {
					return "", e
				}
				if !ok {
					continue
				}
			}
			// A zeroed slot is absent even if the truncated checksum for
			// this particular seed and group happens to be zero.
			if bytes.Equal(b, empty) {
				continue
			}
			value, checked := d.descriptor(i, b)
			if value.invalid {
				// Invalid checksums are absent evidence. A valid checksum attached
				// to an impossible physical range is a contradiction.
				if checked {
					return fmt.Sprintf("checksummed invalid group %d in table %d", i, slot), nil
				}
				continue
			}
			if value.flags&^uint16(7) != 0 {
				return fmt.Sprintf("unsupported flags in group %d", i), nil
			}
			row := &rows[i]
			if slot == 0 {
				row.primary = value
				continue
			}
			if !row.primary.invalid && !sameLocations(row.primary, value) || row.checked > 0 && !sameLocations(row.replica, value) {
				return fmt.Sprintf("conflicting descriptor locations for group %d", i), nil
			}
			if row.checked == 0 {
				row.replica = value
			} else if row.replica != value {
				row.disagreement = true
			}
			row.checked++
		}
	}
	return "", nil
}

// Tables and bitmaps can float within a flex group. Verify the entire
// set of disjoint ranges, without assuming that an inode table is local.
func (d *disk) tableRanges(rows []group) bool {
	t := d.tablesBackup
	width := t.span(d.geometry)
	if width > d.bpg {
		return false
	}
	intervals := make([]f.Span, 0, len(rows)*3+len(t.slots))
	for slot := range t.slots {
		intervals = append(intervals, f.Span{Offset: d.first + slot*d.bpg, Length: width})
	}
	size := (d.ipg*d.inodeSize + d.block - 1) / d.block
	for _, r := range rows {
		intervals = append(intervals, f.Span{Offset: r.blockMap, Length: 1}, f.Span{Offset: r.inodeMap, Length: 1}, f.Span{Offset: r.table, Length: size})
	}
	sort.Slice(intervals, func(i, j int) bool { return intervals[i].Offset < intervals[j].Offset })
	end := d.first
	for _, x := range intervals {
		if !x.Valid() || x.Offset < end || x.End() > d.blocks {
			return false
		}
		end = x.End()
	}
	return true
}

type tablePage struct {
	ref                jbd2.Reference
	sequence           uint32
	revoked, duplicate bool
}

// Transactions are newest first. A revoke or conflicting page blocks
// fallback to an older entry, even when the older checksum is valid.
func tablePages(index jbd2.Index, first, count uint64) map[uint64]tablePage {
	result := make(map[uint64]tablePage)
	for _, tx := range index.Transactions {
		for _, target := range tx.Revoked {
			if target < first || target-first >= count {
				continue
			}
			if _, ok := result[target]; !ok {
				result[target] = tablePage{sequence: tx.Sequence, revoked: true}
			}
		}
		for _, ref := range tx.Blocks {
			if ref.Target < first || ref.Target-first >= count {
				continue
			}
			page, found := result[ref.Target]
			if !found {
				result[ref.Target] = tablePage{ref: ref, sequence: tx.Sequence}
			} else if page.sequence == tx.Sequence {
				page.duplicate = true
				result[ref.Target] = page
			}
		}
	}
	return result
}

// No on-disk writes and no general replay. First obtain a provisional
// journal view through checked table locations and inode extents. A
// bitmap CRC can itself be stale in the copy covering the journal, so
// this view cannot authorize any object. secondaryReady repeats the
// mapping with the final bitmap checks and compares it before listing.
func (s *scanner) recoverTables(ctx context.Context) (string, string, error) {
	d := s.d
	t := d.tablesBackup
	if t == nil || len(t.copies) < 2 || !d.metadata {
		return "", "", f.ErrCorrupt
	}
	rows := make([]tableRow, d.groups)
	for i := range rows {
		rows[i].primary.invalid = true
	}
	for _, slot := range append([]int64{0}, t.copies...) {
		why, e := d.tableRows(ctx, slot, rows)
		if e != nil || why != "" {
			return "", why, e
		}
	}
	provisional := make([]group, d.groups)
	missing := 0
	for i, row := range rows {
		if !row.primary.invalid {
			provisional[i] = row.primary
			continue
		}
		if row.checked < 2 {
			return "", fmt.Sprintf("fewer than two checksummed copies of descriptor %d", i), nil
		}
		if row.disagreement {
			return "", fmt.Sprintf("conflicting backup bitmap evidence for group %d", i), nil
		}
		provisional[i] = row.replica
		missing++
	}
	if missing == 0 {
		return "", "primary descriptors are intact, use normal or backup method", nil
	}
	if !d.tableRanges(provisional) {
		return "", "overlapping or out-of-bounds group metadata", nil
	}
	d.installGroups(provisional)
	h := &history{}
	provisionalDisk := *d
	provisionalDisk.locatingJournal = true
	scratch := scanner{vol: s.vol, d: &provisionalDisk}
	if e := scratch.openInternal(ctx, h); e != nil {
		if isolated(e) || errors.Is(e, jbd2.ErrUnsupported) {
			return "", "cannot establish journal from corroborated descriptors", nil
		}
		return "", "", e
	}
	if h.index.Rejected != 0 || h.index.Barrier != "" || h.index.Head == 0 {
		return "", "incomplete or unanchored journal chain for group table", nil
	}
	s.tableJournal = h.mapping
	perPage := d.block / d.descSize
	pages := tablePages(h.index, uint64(d.first+1), uint64((d.groups-1)/perPage+1))
	selected := append([]group(nil), provisional...)
	replaced := 0
	var proof []string
	for i := int64(0); i < d.groups; i += perPage {
		if e := ctx.Err(); e != nil {
			return "", "", e
		}
		target := d.first + 1 + i/perPage
		page, found := pages[uint64(target)]
		if !found {
			continue
		}
		if page.revoked || page.duplicate {
			return "", fmt.Sprintf("revoked or duplicate journal descriptor block %d", target), nil
		}
		raw, _, err := h.read(ctx, page.ref, d.block)
		if err != nil {
			if isolated(err) {
				return "", "journal descriptor block unreadable", nil
			}
			return "", "", err
		}
		used := false
		for j := i; j < min(d.groups, i+perPage); j++ {
			off := (j - i) * d.descSize
			candidate, _ := d.descriptor(j, raw[off:off+d.descSize])
			if candidate.invalid || candidate.flags&^uint16(7) != 0 || !sameLocations(candidate, provisional[j]) {
				return "", fmt.Sprintf("invalid or conflicting journal descriptor for group %d", j), nil
			}
			if rows[j].primary.invalid {
				selected[j] = candidate
				used = true
				replaced++
			}
		}
		if used && len(proof) < 12 {
			proof = append(proof, fmt.Sprintf("%d@%d:%d", target, page.sequence, page.ref.LogBlock))
		}
	}
	d.installGroups(selected)
	hash := sha256.New()
	bad := 0
	for i, g := range selected {
		if e := ctx.Err(); e != nil {
			return "", "", e
		}
		fmt.Fprintf(hash, "%d/%d/%d/%d/%d/%d/%d\n", i, g.blockMap, g.inodeMap, g.table, g.flags, g.blockCRC, g.inodeCRC)
		if !rows[i].primary.invalid {
			continue
		}
		for _, inode := range []bool{false, true} {
			flag := uint16(2)
			if inode {
				flag = 1
			}
			if g.flags&flag != 0 {
				continue
			}
			_, e := d.allocation(ctx, int64(i), 0, inode)
			if e != nil {
				if !isolated(e) {
					return "", "", e
				}
				// Unknown is never free. Disable only the affected bitmap.
				d.groupsData[i].flags |= flag
				bad++
				if bad <= 16 {
					s.issues = append(s.issues, f.Finding{Check: "ext4 recovered allocation", Result: "unavailable", Reason: fmt.Sprintf("unconfirmed group %d bitmap flag %d", i, flag)})
				}
			}
		}
	}
	reason := fmt.Sprintf("%d/%d descriptors recovered from %d backup tables, %d journal rows, %d replica rows, %d unavailable bitmaps, page@transaction:log %v, fields SHA256 %x", missing, d.groups, len(t.copies), replaced, missing-replaced, bad, proof, hash.Sum(nil))
	return reason, "", nil
}
