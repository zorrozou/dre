// Package btrfs reads immutable, explicitly supplied Btrfs images.
// It never invokes the kernel, follows recorded paths or scans host devices.
package btrfs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
	"math"
	"slices"
	"sort"

	"github.com/zorrozou/dre/internal/xxh64"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/history"
)

var le = binary.LittleEndian
var castagnoli = crc32.MakeTable(crc32.Castagnoli)
var bad = errors.New("inconsistent Btrfs metadata")
var unsupported = errors.New("unsupported Btrfs format")

const superBytes = 4096
const systemStart = 0x32b
const mainSuper = 64 << 10
const maxDevices = 128
const maxLevel = 7
const magic = "_BHRfS_M"

func u16(p []byte, i int) uint16 { return le.Uint16(p[i:]) }
func u32(p []byte, i int) uint32 { return le.Uint32(p[i:]) }
func u64(p []byte, i int) uint64 { return le.Uint64(p[i:]) }
func power(n int64) bool         { return n > 0 && n&(n-1) == 0 }

type uuid [16]byte

func identifier(p []byte, i int) uuid { return uuid(p[i : i+16]) }
func (u uuid) String() string         { return hex.EncodeToString(u[:]) }

type format struct {
	id                                     uuid
	gen, chunkGen                          uint64
	root, chunks, log, total, sector, node int64
	devices                                uint64
	level, chunkLevel                      byte
	sum                                    uint16
	features                               uint64
	system                                 string
}

type device struct {
	id   uint64
	uuid uuid
	size int64
}
type super struct {
	format
	dev device
	at  int64
}
type member struct {
	device
	source f.Member
}
type disk struct {
	format
	vol                 f.Volume
	members             map[uint64]member
	sections            []chunk
	roots               map[uint64]root
	refs                map[[2]uint64]rootRef
	issues              []f.Finding
	nodes, items, bytes int64
	chunkUUID           uuid
	sums                []checksums
	treePages           []int64
}

func (d *disk) note(check, result, why string) {
	x := f.Finding{Check: check, Result: result, Reason: why}
	if len(d.issues) < 64 && !slices.Contains(d.issues, x) {
		d.issues = append(d.issues, x)
	}
}

func checksumSize(n uint16) int {
	switch n {
	case 0:
		return 4
	case 1:
		return 8
	case 2:
		return 32
	}
	return 0
}
func matches(n uint16, expected, raw []byte) bool {
	if len(expected) < checksumSize(n) {
		return false
	}
	switch n {
	case 0:
		return u32(expected, 0) == crc32.Checksum(raw, castagnoli)
	case 1:
		return u64(expected, 0) == xxh64.Checksum(raw)
	case 2:
		s := sha256.Sum256(raw)
		return bytes.Equal(expected[:32], s[:])
	}
	return false
}
func validAddress(at, unit int64) bool {
	return at > 0 && unit > 0 && at%unit == 0 && at <= math.MaxInt64-unit
}
func parseDevice(raw []byte, fs uuid, sector int64) (device, error) {
	var dev device
	if len(raw) != 98 || identifier(raw, 82) != fs || int64(u32(raw, 32)) != sector || u64(raw, 52) != 0 {
		return dev, bad
	}
	dev = device{id: u64(raw, 0), uuid: identifier(raw, 66), size: int64(u64(raw, 8))}
	if dev.id == 0 || dev.uuid == (uuid{}) || dev.size < mainSuper+superBytes || dev.size%sector != 0 || u64(raw, 16) > uint64(dev.size) {
		return device{}, bad
	}
	return dev, nil
}

func parseSuper(a []byte, at, limit int64) (super, error) {
	var s super
	if len(a) != superBytes || string(a[64:72]) != magic || u64(a, 48) != uint64(at) || at < 0 || at > limit-superBytes {
		return s, bad
	}
	s.at = at
	s.id = identifier(a, 32)
	s.sum = u16(a, 196)
	if s.id == (uuid{}) {
		return s, bad
	}
	if checksumSize(s.sum) == 0 {
		return s, unsupported
	}
	if !matches(s.sum, a[:32], a[32:]) {
		return s, bad
	}
	s.gen, s.root, s.chunks, s.log = u64(a, 72), int64(u64(a, 80)), int64(u64(a, 88)), int64(u64(a, 96))
	s.total, s.devices = int64(u64(a, 112)), u64(a, 136)
	s.sector, s.node = int64(u32(a, 144)), int64(u32(a, 148))
	n := int(u32(a, 160))
	s.chunkGen, s.features, s.level, s.chunkLevel = u64(a, 164), u64(a, 188), a[198], a[199]
	if s.gen == 0 || s.chunkGen == 0 || s.chunkGen > s.gen || s.total < mainSuper+superBytes || u64(a, 120) > uint64(s.total) || s.devices == 0 ||
		!power(s.sector) || s.sector < 4096 || s.sector > 65536 || !power(s.node) || s.node < s.sector || s.node > 65536 ||
		s.level > maxLevel || s.chunkLevel > maxLevel || !validAddress(s.root, s.sector) || !validAddress(s.chunks, s.sector) || s.root == s.chunks ||
		n < 97 || n > 2048 {
		return s, bad
	}
	// New metadata UUID, zoned layouts and parity are separate formats.
	// Compression flags allow dispatch on a per-extent basis.
	const known = uint64(0x37f | 1<<11 | 1<<16)
	if s.features & ^known != 0 || s.devices > maxDevices {
		return s, unsupported
	}
	s.system = string(a[systemStart : systemStart+n])
	var err error
	s.dev, err = parseDevice(a[201:299], s.id, s.sector)
	if err != nil || s.dev.size > limit || at > s.dev.size-superBytes {
		return s, bad
	}
	return s, nil
}

type Driver struct{}

func (Driver) Spec() f.Spec { return f.Spec{Name: "btrfs", Version: "12"} }
func (Driver) ValidateMembers(slots []f.Slot) error {
	if len(slots) == 0 || len(slots) > maxDevices {
		return f.ErrRange
	}
	seen := map[string]bool{}
	for _, s := range slots {
		if seen[s.ID] || s.ID == "" || s.Size <= 0 {
			return f.ErrRange
		}
		seen[s.ID] = true
		if s.ID == "data" {
			if s.Role != "data" || s.Missing {
				return f.ErrRange
			}
		} else if s.Role != "btrfs" {
			return f.ErrRange
		}
	}
	if !seen["data"] {
		return f.ErrRange
	}
	return nil
}

func readMember(ctx context.Context, m f.Member) (super, bool, string, error) {
	var current super
	var recognizable bool
	marker := ""
	type rootCopy struct {
		format
		dev device
	}
	var records []history.Checkpoint[rootCopy]
	var positions []int64
	var line string
	for _, at := range superOffsets() {
		if at > m.Size-superBytes {
			continue
		}
		a, ok, err := f.Exact(ctx, m.View, at, superBytes)
		if err != nil {
			return super{}, false, "", err
		}
		if !ok || string(a[64:72]) != magic {
			continue
		}
		s, e := parseSuper(a, at, m.Size)
		if errors.Is(e, unsupported) {
			if current.gen == 0 {
				current = s
			}
			recognizable = true
			marker = "unsupported checksum, feature or member count"
			continue
		}
		if e != nil {
			continue
		}
		recognizable = true
		if len(records) == 0 {
			current = s
			line = fmt.Sprintf("btrfs/%s/device/%d/%s", s.id, s.dev.id, s.dev.uuid)
		} else if current.id != s.id || current.dev.id != s.dev.id || current.dev.uuid != s.dev.uuid {
			return current, true, "conflicting superblock identities or roots", nil
		}
		// Leave the physical location out of equality. Two copies can represent
		// the same generation even though each carries its own disk address.
		records = append(records, history.Checkpoint[rootCopy]{At: history.Stamp{Timeline: line, Order: s.gen}, Source: fmt.Sprintf("%016x", at), State: history.Present, Root: rootCopy{s.format, s.dev}})
		positions = append(positions, at)
	}
	if marker == "" && len(records) > 0 {
		w := history.Window{Timeline: line, Start: 1, End: math.MaxUint64}
		pin, e := history.Select(ctx, w, history.Stamp{Timeline: line, Order: w.End}, records)
		if e != nil {
			return super{}, false, "", e
		}
		root, valid := pin.Root()
		if !valid {
			return current, true, "conflicting superblock identities or roots", nil
		}
		for i, record := range records {
			if record.At == pin.Stamp() {
				current = super{format: root.format, dev: root.dev, at: positions[i]}
				break
			}
		}
	}
	return current, recognizable, marker, nil
}

func probe(ctx context.Context, v f.Volume) (*disk, f.Probe, error) {
	members := v.Members()
	sort.Slice(members, func(i, j int) bool { return members[i].ID < members[j].ID })
	var slots []f.Slot
	for _, m := range members {
		slots = append(slots, f.Slot{ID: m.ID, Role: m.Role, Size: m.Size, Missing: m.View == nil})
	}
	if err := (Driver{}).ValidateMembers(slots); err != nil {
		return nil, f.Probe{}, err
	}
	d := &disk{vol: v, members: map[uint64]member{}}
	p := f.Probe{Reason: "no valid Btrfs superblock in authorized mirrors"}
	uuids := map[uuid]bool{}
	unreadable := false
	for _, m := range members {
		if m.View == nil {
			continue
		}
		s, ok, why, e := readMember(ctx, m)
		if e != nil {
			return nil, f.Probe{}, e
		}
		if !ok {
			unreadable = true
			continue
		}
		if !p.Matched {
			p = f.Probe{Matched: true, VolumeID: s.id.String(), BlockSize: s.sector, Reason: "Btrfs superblock"}
			d.format = s.format
		}
		if why != "" {
			p.Unsupported = why
			return nil, p, nil
		}
		if s.format != d.format {
			p.Unsupported = "member UUID, generation, geometry or root mismatch"
			return nil, p, nil
		}
		if _, dup := d.members[s.dev.id]; dup || uuids[s.dev.uuid] {
			p.Unsupported = "duplicate device or clone"
			return nil, p, nil
		}
		uuids[s.dev.uuid] = true
		d.members[s.dev.id] = member{s.dev, m}
		if s.at != mainSuper {
			d.note("superblock", "backup", fmt.Sprintf("member %d at byte %d", s.dev.id, s.at))
		}
	}
	if !p.Matched {
		return nil, p, nil
	}
	if unreadable || uint64(len(members)) > d.devices {
		p.Unsupported = "unidentified or excess member"
		return nil, p, nil
	}
	if uint64(len(d.members)) < d.devices {
		d.note("device-set", "partial", "one or more filesystem members absent")
	}
	if d.log != 0 {
		d.note("tree-log", "pending", "committed roots only, tree log not replayed")
	}
	p.Reason = fmt.Sprintf("Btrfs generation %d, %d/%d members, node size %d", d.gen, len(d.members), d.devices, d.node)
	if len(d.members) == 1 {
		for _, m := range d.members {
			p.Reason += fmt.Sprintf(", device %d UUID %s, device bytes %d, filesystem bytes %d", m.id, m.uuid, m.size, d.total)
		}
	}
	return d, p, nil
}

func (Driver) Probe(ctx context.Context, v f.Volume) (f.Probe, error) {
	_, p, e := probe(ctx, v)
	return p, e
}
