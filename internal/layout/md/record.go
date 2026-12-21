// Package md inspects Linux MD metadata on unassembled, read-only images.
// Layout offsets follow the Linux UAPI md_p.h. No block device is activated.
package md

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"

	c "github.com/zorrozou/dre/internal/contracts"
)

const magic = 0xa92b4efc
const maxSlots = 256
const sector = 512

func hash(b []byte) string       { x := sha256.Sum256(b); return hex.EncodeToString(x[:]) }
func uuid(b []byte) string       { return hex.EncodeToString(b) }
func u16(b []byte, p int) uint16 { return binary.LittleEndian.Uint16(b[p:]) }
func u32(b []byte, p int) uint32 { return binary.LittleEndian.Uint32(b[p:]) }
func u64(b []byte, p int) uint64 { return binary.LittleEndian.Uint64(b[p:]) }
func sectors(v uint64) int64 {
	if v > math.MaxInt64/sector {
		return -1
	}
	return int64(v) * sector
}

// Fold a sum of little-endian words and the optional final role entry.
// The stored checksum field itself contributes zero.
func checksum(b []byte, skip int) uint32 {
	var total uint64
	for p := 0; p < len(b); p += 4 {
		if p == skip {
			continue
		}
		if len(b)-p == 2 {
			total += uint64(u16(b, p))
		} else {
			total += uint64(u32(b, p))
		}
	}
	return uint32(total) + uint32(total>>32)
}
func geometry(r *c.MDRecord, w c.Span) error {
	if r.Array == "00000000000000000000000000000000" || r.Created == 0 || r.Number < 0 || r.Count < 1 || r.Count > maxSlots {
		return errors.New("invalid array identity or width")
	}
	if !w.Contains(r.Data) || r.Component <= 0 || r.Component > r.Data.Length {
		return errors.New("invalid or truncated data geometry")
	}
	if r.Slot >= slotCount(r) {
		return errors.New("device role outside array")
	}
	switch r.Level {
	case 0, 1, 5, 6, 10:
	default:
		r.Issues = append(r.Issues, "unsupported RAID level")
	}
	if r.Level != 1 && (r.Chunk < sector || r.Chunk%sector != 0 || r.Chunk > 64<<20) {
		r.Issues = append(r.Issues, "unsupported stripe unit")
	}
	if r.Level == 5 && r.Count < 2 || r.Level == 6 && r.Count < 4 || r.Level == 10 && r.Count < 2 {
		return errors.New("invalid array width for level")
	}
	return nil
}

func v1(b []byte, p c.MDProbe, bound c.Span) (*c.MDRecord, error) {
	if len(b) < 256 || u32(b, 4) != 1 {
		return nil, errors.New("incorrect MD 1.x header")
	}
	maximum := u32(b, 220)
	if maximum == 0 || maximum > 1920 || int(maximum) > (len(b)-256)/2 {
		return nil, errors.New("role table outside superblock")
	}
	end := 256 + int(maximum)*2
	if checksum(b[:end], 216) != u32(b, 216) {
		return nil, errors.New("MD 1.x checksum mismatch")
	}
	if u64(b, 136) < 10 {
		return nil, errors.New("data area shorter than ten sectors")
	}
	if sectors(u64(b, 144)) != p.Offset {
		return nil, errors.New("self offset differs from detected location")
	}
	number := u32(b, 160)
	if number >= maximum {
		return nil, errors.New("device number outside role table")
	}
	r := &c.MDRecord{
		Array: uuid(b[16:32]), Created: u64(b, 64), Device: uuid(b[168:184]), Number: int(number), Slot: -1,
		Level: int(int32(u32(b, 72))), Layout: u32(b, 76), Component: sectors(u64(b, 80)), Chunk: sectors(uint64(u32(b, 88))),
		Count: int(u32(b, 92)), Data: c.Span{Offset: sectors(u64(b, 128)), Length: sectors(u64(b, 136))}, Flags: u32(b, 8), Events: u64(b, 200), Clean: u64(b, 208) == math.MaxUint64,
	}
	if r.Count < 1 || r.Count > maxSlots {
		return nil, errors.New("invalid array width")
	}
	if u32(b, 12) != 0 || u32(b, 224) != 0 && u32(b, 224) != 512 && u32(b, 224) != 4096 {
		r.Issues = append(r.Issues, "unrecognized header fields")
	}
	for _, v := range b[228:256] {
		if v != 0 {
			r.Issues = append(r.Issues, "nonzero reserved fields")
			break
		}
	}
	if r.Flags&4 != 0 {
		ch := &c.MDChange{Level: int(int32(u32(b, 100))), Position: sectors(u64(b, 104)), Delta: int(int32(u32(b, 112))), Layout: u32(b, 116), Chunk: sectors(uint64(u32(b, 120)))}
		ch.Backward = ch.Delta < 0 || r.Flags&32 != 0
		if r.Flags&64 != 0 {
			ch.Shift = int64(int32(u32(b, 124))) * sector
		}
		r.Change = ch
		if ch.Delta < -maxSlots || ch.Delta > maxSlots || r.Count-ch.Delta < 1 || r.Count-ch.Delta > maxSlots {
			return nil, errors.New("invalid previous MD width")
		}
		if ch.Level != r.Level || (r.Level != 5 && r.Level != 6) || ch.Chunk < sector || ch.Chunk > 64<<20 || ch.Position < 0 || (r.Flags&32 != 0 && ch.Delta != 0) || r.Flags&(2|16|128) != 0 {
			r.Issues = append(r.Issues, "unsupported or incomplete reshape geometry")
		}
	} else if r.Flags&(32|64) != 0 {
		r.Issues = append(r.Issues, "reshape features without active reshape")
	}
	roles := b[256:end]
	// Spare tail capacity can vary with metadata placement. Keep the active
	// number -> slot assignments for exact cross-device comparison.
	last := len(roles)
	for last >= 2 && u16(roles, last-2) == 0xffff {
		last -= 2
	}
	r.RoleMap = hash(roles[:last])
	slot := u16(roles, int(number)*2)
	switch slot {
	case 0xffff:
		r.Role = "spare"
	case 0xfffe:
		r.Role = "faulty"
	case 0xfffd:
		r.Role = "journal"
	default:
		if slot >= 0xff00 {
			return nil, errors.New("unknown device role")
		}
		r.Slot = int(slot)
		r.Role = "active"
	}
	if r.Device == "00000000000000000000000000000000" {
		r.Issues = append(r.Issues, "device UUID absent")
	}
	active := make(map[uint16]bool)
	for i := 0; i < len(roles); i += 2 {
		value := u16(roles, i)
		if value >= 0xff00 {
			if value < 0xfffd {
				return nil, errors.New("undefined entry in device role table")
			}
			continue
		}
		if int(value) >= slotCount(r) {
			return nil, errors.New("invalid slot in device role table")
		}
		if active[value] {
			r.Issues = append(r.Issues, "multiple device numbers assigned the same slot")
			break
		}
		active[value] = true
	}
	if r.Flags&2 != 0 && r.Role == "active" {
		r.Role = "recovering"
		n := sectors(u64(b, 152))
		if n < 0 || n > r.Component {
			r.Issues = append(r.Issues, "invalid recovery offset")
		} else if r.Flags&(1|4|16|128) == 0 && r.Level != 0 {
			r.Recovered = n
		}
	}
	if r.Flags&16 != 0 {
		r.Role = "replacement"
	}

	if r.Flags&8 != 0 {
		r.Issues = append(r.Issues, "unresolved bad block log")
	}
	if unsupported := r.Flags &^ uint32(1|2|4|8|16|32|64|4096); unsupported != 0 {
		r.Issues = append(r.Issues, fmt.Sprintf("unhandled MD features %#x", unsupported))
	}
	if r.Flags&4096 != 0 && r.Level != 0 {
		r.Issues = append(r.Issues, "RAID0 layout flag on other level")
	}
	if r.Flags&1 != 0 && !r.Clean {
		r.Issues = append(r.Issues, "bitmap may contain unsynchronized regions")
	}
	if err := geometry(r, bound); err != nil {
		return nil, err
	}
	block := int64(512)
	if u32(b, 224) == 4096 {
		block = 4096
	}
	header := (int64(end) + block - 1) / block * block
	if p.Version == "1.0" && r.Data.End() > p.Offset || p.Version != "1.0" && r.Data.Offset < p.Offset+header {
		return nil, errors.New("data collides with metadata")
	}
	if ch := r.Change; ch != nil {
		if ch.Shift > 0 && r.Data.Offset > math.MaxInt64-ch.Shift {
			return nil, errors.New("invalid reshaped start")
		}
		data := c.Span{Offset: r.Data.Offset + ch.Shift, Length: r.Component}
		if !bound.Contains(data) || p.Version == "1.0" && data.End() > p.Offset || p.Version != "1.0" && data.Offset < p.Offset+header {
			return nil, errors.New("reshaped data outside available area")
		}
	}
	return r, nil
}

func legacy(b []byte, p c.MDProbe, bound c.Span) (*c.MDRecord, error) {
	if len(b) != 4096 || u32(b, 4) != 0 || u32(b, 8) != 90 {
		return nil, errors.New("expected little-endian MD 0.90")
	}
	if checksum(b, 152) != u32(b, 152) {
		return nil, errors.New("MD 0.90 checksum mismatch")
	}
	id := fmt.Sprintf("%08x%08x%08x%08x", u32(b, 20), u32(b, 52), u32(b, 56), u32(b, 60))
	n := u32(b, 3968)
	if n >= 27 || u32(b, 40) > 27 {
		return nil, errors.New("legacy role table overflow")
	}
	r := &c.MDRecord{
		Array: id, Created: uint64(u32(b, 24)), Number: int(n), Slot: -1, Level: int(int32(u32(b, 28))), Component: int64(u32(b, 32)) * 1024,
		Count: int(u32(b, 40)), Data: c.Span{Length: p.Offset}, Events: u64(b, 156), Clean: u32(b, 132)&1 != 0, Layout: u32(b, 256), Chunk: int64(u32(b, 260)), Flags: u32(b, 132),
	}
	var roles []byte
	for i := 0; i < 27; i++ {
		at := 512 + i*128
		roles = append(roles, b[at+12:at+20]...)
	}
	r.RoleMap = hash(roles)
	local := 512 + r.Number*128
	if u32(b, local) != n || u32(b, local+12) != u32(b, 3980) || u32(b, local+16) != u32(b, 3984) {
		return nil, errors.New("active descriptor conflicts with role table")
	}
	state := u32(b, 3984)
	switch {
	case state&1 != 0:
		r.Role = "faulty"
	case state&8 != 0:
		r.Role = "removed"
	case state&6 == 6:
		r.Role = "active"
		if u32(b, 3980) >= uint32(r.Count) {
			return nil, errors.New("invalid legacy slot")
		}
		r.Slot = int(u32(b, 3980))
	default:
		r.Role = "spare"
	}
	if u32(b, 132)&^uint32(1|256) != 0 {
		r.Issues = append(r.Issues, "legacy array state requires review")
	}
	if err := geometry(r, bound); err != nil {
		return nil, err
	}
	return r, nil
}
