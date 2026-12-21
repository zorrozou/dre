package partition

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	c "github.com/zorrozou/dre/internal/contracts"
)

type mbrEntry struct {
	kind       byte
	rel, count uint64
	number     int
}

func extended(kind byte) bool { return kind == 5 || kind == 0x0f || kind == 0x85 }
func entries(b []byte) ([]mbrEntry, bool) {
	var list []mbrEntry
	if len(b) < 512 || le.Uint16(b[510:]) != 0xaa55 {
		return nil, false
	}
	for i := 0; i < 4; i++ {
		slot := b[446+i*16 : 462+i*16]
		row := mbrEntry{slot[4], uint64(le.Uint32(slot[8:])), uint64(le.Uint32(slot[12:])), i + 1}
		if row.kind == 0 && row.rel == 0 && row.count == 0 {
			continue
		}
		if slot[0] != 0 && slot[0] != 0x80 || row.kind == 0 || row.count == 0 || row.rel == 0 {
			return list, false
		}
		list = append(list, row)
	}
	return list, true
}
func (d disk) mbr() (c.PartitionTable, bool, error) {
	var tab c.PartitionTable
	b, ok, e := d.read(0, 512)
	if e != nil || !ok || le.Uint16(b[510:]) != 0xaa55 {
		return tab, false, e
	}
	rows, ok := entries(b)
	if ok && len(rows) == 0 {
		return tab, false, nil
	}
	protect := false
	for _, r := range rows {
		if r.kind == 0xee {
			protect = true
		}
	}
	if ok && protect && len(rows) == 1 && rows[0].rel == 1 {
		return tab, true, nil
	}
	tab = c.PartitionTable{Scheme: "mbr", Role: "primary", DiskID: fmt.Sprintf("%08x", le.Uint32(b[440:])), Sector: d.sector}
	invalid := func(why string) (c.PartitionTable, bool, error) { tab.Reason = why; return tab, protect, nil }
	if !ok {
		return invalid("invalid MBR slot")
	}
	digest := sha256.New()
	digest.Write(b[440:512])
	var primary []c.Partition
	var ext mbrEntry
	for _, row := range rows {
		if row.kind == 0xee {
			continue
		}
		p, ok := d.part(row.number, fmt.Sprintf("0x%02x", row.kind), row.rel, row.count)
		if !ok {
			return invalid("invalid primary bounds")
		}
		primary = append(primary, p)
		if extended(row.kind) {
			if ext.kind != 0 {
				return invalid("multiple extended containers")
			}
			ext = row
		} else {
			tab.Partitions = append(tab.Partitions, p)
		}
	}
	if overlap(primary) {
		return invalid("overlapping primary slots")
	}
	if ext.kind != 0 {
		// A data entry is relative to its EBR. The next EBR is relative to
		// the start of the original extended partition.
		at, end := ext.rel, ext.rel+ext.count
		visited := map[uint64]bool{}
		var occupied []c.Partition
		number := 5
		for at != 0 {
			if at < ext.rel || at >= end || visited[at] || len(visited) >= 1024 {
				return invalid("invalid or cyclic EBR chain")
			}
			visited[at] = true
			block, yes, err := d.read(at, 512)
			if err != nil {
				return tab, protect, err
			}
			if !yes {
				return invalid("unavailable EBR")
			}
			list, good := entries(block)
			if !good {
				return invalid("invalid EBR")
			}
			digest.Write(block[446:512])
			sector, yes := d.part(0, "ebr", at, 1)
			if !yes {
				return invalid("invalid EBR bounds")
			}
			occupied = append(occupied, sector)
			next := uint64(0)
			found := false
			for _, row := range list {
				if extended(row.kind) {
					if next != 0 || row.rel+row.count > ext.count {
						return invalid("EBR link outside container")
					}
					next = ext.rel + row.rel
					continue
				}
				start := at + row.rel
				if row.kind == 0xee || found || start >= end || row.count > end-start {
					return invalid("invalid logical partition")
				}
				p, yes := d.part(number, fmt.Sprintf("0x%02x", row.kind), start, row.count)
				if !yes {
					return invalid("logical partition overflow")
				}
				tab.Partitions = append(tab.Partitions, p)
				occupied = append(occupied, p)
				found = true
				number++
			}
			if !found && next == 0 {
				return invalid("empty EBR")
			}
			at = next
		}
		if overlap(occupied) {
			return invalid("overlapping data or EBR")
		}
	}
	tab.TableID = hex.EncodeToString(digest.Sum(nil))
	tab.Valid = true
	return tab, protect, nil
}
