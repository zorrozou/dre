package partition

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash/crc32"
	"unicode/utf16"

	c "github.com/zorrozou/dre/internal/contracts"
)

func zero(b []byte) bool {
	for _, v := range b {
		if v != 0 {
			return false
		}
	}
	return true
}
func guid(b []byte) string {
	return fmt.Sprintf("%08x-%04x-%04x-%x-%x", le.Uint32(b), le.Uint16(b[4:]), le.Uint16(b[6:]), b[8:10], b[10:16])
}
func name(b []byte) string {
	var units []uint16
	for len(b) >= 2 {
		n := le.Uint16(b)
		if n == 0 {
			break
		}
		units = append(units, n)
		b = b[2:]
	}
	return string(utf16.Decode(units))
}

func (d disk) gpt(lba uint64) (c.PartitionTable, uint64, error) {
	var tab c.PartitionTable
	b, ok, e := d.read(lba, d.sector)
	if e != nil || !ok || string(b[:8]) != "EFI PART" {
		return tab, 0, e
	}
	tab = c.PartitionTable{Scheme: "gpt", Role: "primary", Sector: d.sector, LBA: lba}
	if lba != 1 {
		tab.Role = "backup"
	}
	invalid := func(why string) (c.PartitionTable, uint64, error) { tab.Reason = why; return tab, 0, nil }
	headerSize := int64(le.Uint32(b[12:]))
	if le.Uint32(b[8:]) != 0x10000 || headerSize < 92 || headerSize > d.sector || le.Uint32(b[20:]) != 0 {
		return invalid("unsupported header")
	}
	sum := crc32.Update(0, crc32.IEEETable, b[:16])
	sum = crc32.Update(sum, crc32.IEEETable, []byte{0, 0, 0, 0})
	if crc32.Update(sum, crc32.IEEETable, b[20:headerSize]) != le.Uint32(b[16:]) {
		return invalid("header CRC32 mismatch")
	}
	self, other := le.Uint64(b[24:]), le.Uint64(b[32:])
	first, last := le.Uint64(b[40:]), le.Uint64(b[48:])
	entries := le.Uint64(b[72:])
	count, unit := uint64(le.Uint32(b[80:])), uint64(le.Uint32(b[84:]))
	if self != lba || other == self || min(self, other) != 1 || first > last || last >= max(self, other) || zero(b[56:72]) {
		return invalid("inconsistent header location or boundaries")
	}
	if _, ok := d.span(max(self, other), 1); !ok {
		return invalid("overflowing disk size")
	}
	if count == 0 || count > 16384 || unit < 128 || unit > 4096 || unit&(unit-1) != 0 || unit*count > 4<<20 {
		return invalid("invalid or excessive entry geometry")
	}
	reserved := (max(uint64(16384), count*unit) + uint64(d.sector) - 1) / uint64(d.sector)
	n := (count*unit + uint64(d.sector) - 1) / uint64(d.sector)
	if first < 2+reserved || max(self, other)-last <= reserved {
		return invalid("insufficient space reserved for arrays")
	}
	if self == 1 {
		if entries < 2 || entries > first-n {
			return invalid("primary array overlaps data")
		}
	} else if entries <= last || entries > self-n {
		return invalid("backup array overlaps data")
	}
	array, ok, e := d.read(entries, int64(count*unit))
	if e != nil {
		return tab, 0, e
	}
	if !ok {
		return invalid("entry array is incomplete")
	}
	if crc32.ChecksumIEEE(array) != le.Uint32(b[88:]) {
		return invalid("entry array CRC32 mismatch")
	}
	tab.DiskID = guid(b[56:72])
	used := make(map[string]bool)
	for i := 0; i < int(count); i++ {
		if e = d.ctx.Err(); e != nil {
			return tab, 0, e
		}
		p := array[uint64(i)*unit : uint64(i+1)*unit]
		if zero(p[:16]) {
			continue
		}
		if len(tab.Partitions) >= 4096 {
			return invalid("too many populated entries")
		}
		start, stop := le.Uint64(p[32:]), le.Uint64(p[40:])
		if start < first || start > stop || stop > last {
			return invalid("entry outside usable LBAs")
		}
		part, ok := d.part(i+1, guid(p[:16]), start, stop-start+1)
		if !ok {
			return invalid("partition arithmetic overflow")
		}
		part.UUID = guid(p[16:32])
		part.Name = name(p[56:128])
		part.Attributes = le.Uint64(p[48:])
		if zero(p[16:32]) || used[part.UUID] {
			return invalid("missing or duplicate partition UUID")
		}
		used[part.UUID] = true
		tab.Partitions = append(tab.Partitions, part)
	}
	if overlap(tab.Partitions) {
		return invalid("overlapping GPT entries")
	}
	// Compare all entry bytes (including attributes and unused slots), disk
	// identity, usable LBAs and geometry. CRC equality alone is insufficient.
	h := sha256.New()
	h.Write(b[8:16])
	h.Write(b[40:72])
	h.Write(b[80:88])
	h.Write(b[92:headerSize])
	h.Write(array)
	var limit [8]byte
	le.PutUint64(limit[:], max(self, other))
	h.Write(limit[:])
	tab.TableID = hex.EncodeToString(h.Sum(nil))
	tab.Valid = true
	return tab, other, nil
}
