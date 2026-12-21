// Package ubi interprets a closed set of offline UBI v1 physical blocks.
// No physical media, attach operations, writes, or kernel devices are used.
package ubi

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"math"

	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

const (
	Algorithm   = "ubi/1"
	layoutID    = 0x7fffefff
	dynamic     = 1
	static      = 2
	tableSize   = 172
	maxVolumes  = 128
	maxPhysical = 1 << 17
	maxLogical  = 1 << 20
)

func Validate(o c.UBIOptions, size, length int64) error {
	power := func(n int64) bool { return n >= 1 && n&(n-1) == 0 }
	if !power(o.EraseSize) || o.EraseSize < 16384 || o.EraseSize > 16<<20 || !power(o.MinIO) || o.MinIO > o.EraseSize/2 || size <= 0 || size%o.EraseSize != 0 || length <= 0 {
		return c.ErrRange
	}
	if size/o.EraseSize > maxPhysical || length > maxLogical*o.EraseSize {
		return c.ErrBudget
	}
	if o.Volume == "" || !f.ValidText(o.Volume, 127) {
		return c.ErrGrant
	}
	return nil
}

type ec struct {
	seq       uint32
	vid, data int64
}

type header struct {
	block                int64
	vol, logical         uint32
	kind                 byte
	copied               bool
	size, used, pad, crc uint32
	seq                  uint64
}

type volume struct {
	id, reserved, pad uint32
	kind              byte
	name              string
	updating          bool
}

var be = binary.BigEndian

func digest(b []byte) uint32 { return ^crc32.ChecksumIEEE(b) }
func filled(b []byte, v byte) bool {
	for _, x := range b {
		if x != v {
			return false
		}
	}
	return true
}
func valid(b []byte, n int) bool { return len(b) == n && digest(b[:n-4]) == be.Uint32(b[n-4:]) }

func decodeEC(b []byte, o c.UBIOptions) (ec, error) {
	if !valid(b, 64) || string(b[:4]) != "UBI#" || b[4] != 1 || !filled(b[5:8], 0) || be.Uint64(b[8:]) > math.MaxInt32 || !filled(b[28:60], 0) {
		return ec{}, c.ErrCorrupt
	}
	h := ec{vid: int64(be.Uint32(b[16:])), data: int64(be.Uint32(b[20:])), seq: be.Uint32(b[24:])}
	if h.vid < 64 || h.vid%4 != 0 || h.data < h.vid+64 || h.data%o.MinIO != 0 || h.data > o.EraseSize-tableSize || o.ImageSeq != 0 && h.seq != o.ImageSeq {
		return ec{}, c.ErrCorrupt
	}
	return h, nil
}
func decodeVID(b []byte, block, leb int64) (header, error) {
	if !valid(b, 64) || string(b[:4]) != "UBI!" || b[4] != 1 || b[5] < 1 || b[5] > 2 || b[6] > 1 || !filled(b[16:20], 0) || !filled(b[36:40], 0) || !filled(b[48:60], 0) {
		return header{}, c.ErrCorrupt
	}
	h := header{block: block, kind: b[5], copied: b[6] == 1, vol: be.Uint32(b[8:]), logical: be.Uint32(b[12:]), size: be.Uint32(b[20:]), used: be.Uint32(b[24:]), pad: be.Uint32(b[28:]), crc: be.Uint32(b[32:]), seq: be.Uint64(b[40:])}
	if h.vol == layoutID {
		if b[7] != 5 || h.logical >= 2 || h.kind != dynamic || h.copied || h.pad != 0 {
			return header{}, c.ErrCorrupt
		}
	} else if h.vol >= maxVolumes || b[7] != 0 {
		return header{}, c.ErrCorrupt
	}
	if h.logical >= maxLogical || h.used > maxLogical || int64(h.pad) >= leb || int64(h.size)+int64(h.pad) > leb {
		return header{}, c.ErrCorrupt
	}
	if h.kind == static {
		if h.used == 0 || h.logical >= h.used || h.size == 0 || h.logical+1 < h.used && int64(h.size)+int64(h.pad) != leb {
			return header{}, c.ErrCorrupt
		}
	} else if h.used != 0 || !h.copied && (h.size != 0 || h.crc != 0) || h.copied && h.size == 0 {
		return header{}, c.ErrCorrupt
	}
	return h, nil
}

// A table without a valid CRC for every record cannot be a source.
// Once checksums pass, unsupported semantics must not be hidden by fallback.
func tableOK(b []byte) bool {
	if len(b) == 0 || len(b)%tableSize != 0 || len(b) > maxVolumes*tableSize {
		return false
	}
	for len(b) > 0 {
		if !valid(b[:tableSize], tableSize) {
			return false
		}
		b = b[tableSize:]
	}
	return true
}
func volumes(b []byte, leb, minIO int64) (map[uint32]volume, error) {
	if !tableOK(b) || leb < 1 || minIO < 1 {
		return nil, c.ErrCorrupt
	}
	m := map[uint32]volume{}
	names := map[string]bool{}
	for i := 0; i < len(b)/tableSize; i++ {
		r := b[i*tableSize : (i+1)*tableSize]
		n := be.Uint32(r)
		if n == 0 {
			if !filled(r[:168], 0) {
				return nil, c.ErrCorrupt
			}
			continue
		}
		a := int64(be.Uint32(r[4:]))
		pad := be.Uint32(r[8:])
		length := int(be.Uint16(r[14:]))
		if n > maxLogical || a < 1 || a > leb || a != 1 && a%minIO != 0 || leb%a != int64(pad) || r[12] < 1 || r[12] > 2 || r[13] > 1 || length == 0 || length > 127 || r[16+length] != 0 || !filled(r[144:168], 0) {
			return nil, c.ErrCorrupt
		}
		name := r[16 : 16+length]
		if bytes.IndexByte(name, 0) >= 0 || !f.ValidText(string(name), 127) || names[string(name)] {
			return nil, c.ErrCorrupt
		}
		names[string(name)] = true
		m[uint32(i)] = volume{id: uint32(i), reserved: n, pad: pad, kind: r[12], name: string(name), updating: r[13] == 1}
	}
	return m, nil
}
