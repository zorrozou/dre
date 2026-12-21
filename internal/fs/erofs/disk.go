// Package erofs recovers named regular files from immutable, authorized
// EROFS images. Chunk references name device slots, never external paths.
package erofs

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"slices"
	"strconv"
	"strings"

	"github.com/zorrozou/dre/pkg/cluster"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

type Driver struct{}

func (Driver) Spec() f.Spec { return f.Spec{Name: "erofs", Version: "4"} }
func (Driver) Features() f.Features {
	return f.Features{Live: true, Codecs: []string{"deflate", "lz4", "zstd"}}
}

var le = binary.LittleEndian

func u16(x []byte) uint16 { return le.Uint16(x) }
func u32(x []byte) uint32 { return le.Uint32(x) }
func u64(x []byte) uint64 { return le.Uint64(x) }
func id(n uint64) string  { return strconv.FormatUint(n, 10) }
func allZero(b []byte) bool {
	for _, x := range b {
		if x != 0 {
			return false
		}
	}
	return true
}
func round(n, a int64) int64 { return (n + a - 1) & ^(a - 1) }
func deviceSlot(role string) int {
	if role == "data" {
		return 0
	}
	suffix, ok := strings.CutPrefix(role, "erofs-")
	i, e := strconv.Atoi(suffix)
	if !ok || e != nil || i < 1 || i > 32 || strconv.Itoa(i) != suffix {
		return -1
	}
	return i
}
func (Driver) ValidateMembers(slots []f.Slot) error {
	if len(slots) == 0 || len(slots) > 33 {
		return f.ErrRange
	}
	used := map[int]bool{}
	ids := map[string]bool{}
	for _, m := range slots {
		i := deviceSlot(m.Role)
		if i < 0 || i >= len(slots) || used[i] || ids[m.ID] || m.ID == "" || m.Size < 1 || i == 0 && (m.Missing || m.ID != "data") || i != 0 && m.ID == "data" {
			return f.ErrRange
		}
		used[i] = true
		ids[m.ID] = true
	}
	return nil
}

type disk struct {
	compression      compression
	headerEnd        int64
	v                f.Volume
	m                f.Member
	slots            []f.Slot
	devices          []cluster.Device
	id               string
	unit, size, meta int64
	root, inos       uint64
	flags            uint32
	structural       []u.Claim
}

func (d *disk) exact(ctx context.Context, off, n int64) ([]byte, error) {
	if !(f.Span{Length: d.size}).Contains(f.Span{Offset: off, Length: n}) {
		return nil, f.ErrCorrupt
	}
	b, ok, e := f.Exact(ctx, d.m.View, off, n)
	if e != nil {
		return nil, e
	}
	if !ok {
		return nil, f.ErrGap
	}
	return b, nil
}

func probe(ctx context.Context, v f.Volume) (*disk, f.Probe, error) {
	p := f.Probe{Reason: "no validated EROFS header"}
	members := v.Members()
	d := &disk{v: v}
	for _, m := range members {
		d.slots = append(d.slots, f.Slot{ID: m.ID, Role: m.Role, Size: m.Size, Missing: m.View == nil})
	}
	if len(members) == 1 && members[0].Role == "data" && members[0].View != nil {
		d.m = members[0]
	} else {
		if e := (Driver{}).ValidateMembers(d.slots); e != nil {
			return nil, p, e
		}
		d.m, _ = v.Member("data")
	}
	if d.m.Size < 1152 {
		return nil, p, nil
	}
	b, ok, e := f.Exact(ctx, d.m.View, 1024, 128)
	if e != nil || !ok || u32(b) != 0xe0f5e1e2 || b[12] < 9 || b[12] > 16 {
		return nil, p, e
	}
	d.unit = 1 << b[12]
	d.size = int64(u32(b[36:])) * d.unit
	d.meta = int64(u32(b[40:])) * d.unit
	d.root = uint64(u16(b[14:]))
	d.inos = u64(b[16:])
	d.flags = u32(b[80:])
	if d.size < 1152 || d.size > d.m.Size || d.meta > d.size-32 || d.inos == 0 || d.root > uint64((d.size-d.meta-32)/32) || d.meta+int64(d.root)*32 < 1152 {
		return nil, p, nil
	}
	compat := u32(b[8:])
	if compat&1 != 0 {
		n := d.unit
		if n > 1024 {
			n -= 1024
		}
		raw, ok, e := f.Exact(ctx, d.m.View, 1024, n)
		if e != nil || !ok {
			return nil, p, e
		}
		stored := u32(raw[4:])
		clear(raw[4:8])
		if ^crc32.Checksum(raw, crc32.MakeTable(crc32.Castagnoli)) != stored {
			return nil, p, nil
		}
	}
	h := sha256.New()
	h.Write(b)
	d.headerEnd = recordBase
	unsupported := ""
	count := int(u16(b[86:]))
	if d.flags & ^uint32(1|2|4|8) != 0 || b[13] != 0 || b[90] != 0 || compat & ^uint32(7) != 0 {
		unsupported = "unhandled EROFS addressing, compression or metadata flags"
	} else {
		raw, err := d.readCompression(ctx, u16(b[84:]))
		if err == f.ErrGap {
			return nil, p, nil
		}
		if err == f.ErrCorrupt {
			unsupported = "unsupported EROFS compression configuration"
		} else if err != nil {
			return nil, p, err
		} else {
			h.Write(raw)
			d.headerEnd += int64(len(raw))
			if d.meta+int64(d.root)*32 < d.headerEnd {
				return nil, p, nil
			}
		}
	}
	d.structural = append(d.structural, u.Claim{Member: d.m.ID, Span: f.Span{Length: d.headerEnd}})
	if unsupported == "" && (count != len(members)-1 || count > 32 || (count > 0) != (d.flags&8 != 0)) {
		unsupported = "supply exactly one named member or missing member per EROFS device slot"
	} else if unsupported == "" && count > 0 {
		at := int64(u16(b[88:])) * 128
		if at < d.headerEnd {
			return nil, p, nil
		}
		slots, e := d.exact(ctx, at, int64(count)*128)
		if e == f.ErrGap || e == f.ErrCorrupt {
			return nil, p, nil
		}
		if e != nil {
			return nil, p, e
		}
		h.Write(slots)
		d.structural = append(d.structural, u.Claim{Member: d.m.ID, Span: f.Span{Offset: at, Length: int64(len(slots))}})
		next := d.size
		for i := 1; i <= count; i++ {
			r := slots[(i-1)*128 : i*128]
			length := int64(u32(r[64:])) * d.unit
			base := int64(u32(r[68:])) * d.unit
			if length == 0 || base != next || !allZero(r[72:]) {
				return nil, p, nil
			}
			next += length
			for _, m := range members {
				if deviceSlot(m.Role) != i {
					continue
				}
				if m.Size != length {
					unsupported = "incorrect EROFS extra device length"
				}
				d.devices = append(d.devices, cluster.Device{Slot: uint32(i), Member: m.ID, Size: length})
			}
		}
	}
	d.devices = append([]cluster.Device{{Slot: 0, Member: d.m.ID, Size: d.size}}, d.devices...)
	d.id = fmt.Sprintf("erofs-%x", h.Sum(nil))
	p = f.Probe{Matched: true, VolumeID: d.id, BlockSize: d.unit, Unsupported: unsupported, Reason: "EROFS superblock, device geometry and root bounds"}
	return d, p, nil
}

func (Driver) Probe(ctx context.Context, v f.Volume) (f.Probe, error) {
	_, p, e := probe(ctx, v)
	return p, e
}
func (Driver) Open(ctx context.Context, v f.Volume, p f.Probe) (f.Scanner, error) {
	d, now, e := probe(ctx, v)
	if e != nil {
		return nil, e
	}
	if d == nil || p != now || p.Unsupported != "" {
		return nil, f.ErrCorrupt
	}
	s := &scanner{}
	e = d.scan(ctx, s)
	if e == f.ErrGap || e == f.ErrCorrupt {
		s.files = nil
		s.note("uncertain root, directory ancestry or overlapping metadata")
		return s, nil
	}
	return s, e
}

type scanner struct {
	files []f.Object
	notes []f.Finding
}

func (s *scanner) note(why string) {
	if len(s.notes) < 64 {
		s.notes = append(s.notes, f.Finding{Check: "EROFS namespace", Result: "unavailable", Reason: why})
	}
}
func (s *scanner) Next(ctx context.Context, cur uint64, limit int) (f.Batch, error) {
	if e := ctx.Err(); e != nil {
		return f.Batch{}, e
	}
	if limit < 1 || cur > uint64(len(s.files)) {
		return f.Batch{}, f.ErrRange
	}
	var b f.Batch
	if cur == 0 {
		b.Issues = slices.Clone(s.notes)
	}
	i, cost := int(cur), 0
	for i < len(s.files) && len(b.Objects) < min(limit, 64) && cost < 4096 {
		obj := s.files[i]
		b.Objects = append(b.Objects, obj)
		cost += len(obj.Runs) + len(obj.Links)
		i++
	}
	b.Next = uint64(i)
	b.Done = i == len(s.files)
	return b, nil
}
