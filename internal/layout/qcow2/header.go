// Package qcow2 opens a bounded active table with explicitly authorized
// parent images. No filenames or URIs inside an image are ever followed.
package qcow2

import (
	"bytes"
	"context"
	"encoding/binary"
	"hash"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

const Algorithm = "qcow2/1"
const (
	copied    = uint64(1) << 63
	addr      = uint64(0x00fffffffffffe00)
	maxTables = 64 << 20
	maxClaims = 1 << 18
)

func u32(b []byte, i int) uint32 { return binary.BigEndian.Uint32(b[i:]) }
func u64(b []byte, i int) uint64 { return binary.BigEndian.Uint64(b[i:]) }

type header struct {
	size, cluster, l1, l1Count, refs, refSize int64
	version                                   uint32
	backing                                   bool
	format                                    string
}

func parse(b []byte) (header, error) {
	var h header
	if len(b) < 104 || u32(b, 0) != 0x514649fb {
		return h, c.ErrCorrupt
	}
	h.version = u32(b, 4)
	shift := u32(b, 20)
	if h.version != 2 && h.version != 3 || shift < 9 || shift > 21 {
		return h, c.ErrCorrupt
	}
	h.cluster = 1 << shift
	if len(b) != int(h.cluster) {
		return h, c.ErrCorrupt
	}
	h.size = int64(u64(b, 24))
	h.l1Count = int64(u32(b, 36))
	h.l1 = int64(u64(b, 40))
	h.refs = int64(u64(b, 48))
	h.refSize = int64(u32(b, 56)) * h.cluster
	width := h.cluster * (h.cluster / 8)
	if h.size <= 0 || h.size%512 != 0 || h.l1Count != (h.size-1)/width+1 || h.l1Count > 1<<20 || h.refSize < 1 || h.refSize > 8<<20 {
		return h, c.ErrCorrupt
	}
	if u32(b, 32) != 0 || u32(b, 60) != 0 || u64(b, 64) != 0 {
		return h, c.ErrGrant
	}
	off := int64(72)
	if h.version == 3 {
		off = int64(u32(b, 100))
		if off < 104 || off > h.cluster || off%8 != 0 || u64(b, 72) != 0 || u64(b, 80)&^1 != 0 || u64(b, 88) != 0 || u32(b, 96) != 4 {
			return h, c.ErrGrant
		}
		if off > 104 && b[104] != 0 {
			return h, c.ErrGrant
		}
	}
	name, n := int64(u64(b, 8)), int64(u32(b, 16))
	limit := h.cluster
	if name != 0 {
		if name < off || n == 0 || n > 1023 || name > h.cluster-n || bytes.IndexByte(b[name:name+n], 0) >= 0 {
			return h, c.ErrCorrupt
		}
		h.backing = true
		limit = name
	} else if n != 0 {
		return h, c.ErrCorrupt
	}
	seen := false
	for off < limit {
		if limit-off < 8 {
			return h, c.ErrCorrupt
		}
		tag, count := u32(b, int(off)), int64(u32(b, int(off)+4))
		off += 8
		if count > limit-off {
			return h, c.ErrCorrupt
		}
		switch tag {
		case 0:
			if count != 0 {
				return h, c.ErrCorrupt
			}
			return h, nil
		case 0xe2792aca:
			if !h.backing || h.format != "" || count > 5 {
				return h, c.ErrCorrupt
			}
			h.format = string(b[off : off+count])
			if h.format != "raw" && h.format != "qcow2" {
				return h, c.ErrGrant
			}
		case 0x6803f857:
			if seen || count%48 != 0 {
				return h, c.ErrCorrupt
			}
			seen = true
		default:
			return h, c.ErrGrant
		}
		off += (count + 7) &^ 7
		if off > limit {
			return h, c.ErrCorrupt
		}
	}
	return h, nil
}

type budget struct {
	bytes, claims int64
	evidence      hash.Hash
}

func (b *budget) read(ctx context.Context, v content.View, at, n int64) ([]byte, error) {
	if n > b.bytes {
		return nil, c.ErrBudget
	}
	if !(c.Span{Offset: at, Length: n}).Valid() {
		return nil, c.ErrCorrupt
	}
	b.bytes -= n
	data, ok, e := content.Exact(ctx, v, at, n)
	if e != nil {
		return nil, e
	}
	if !ok {
		return nil, content.ErrGap
	}
	var label [16]byte
	binary.BigEndian.PutUint64(label[:8], uint64(at))
	binary.BigEndian.PutUint64(label[8:], uint64(n))
	b.evidence.Write(label[:])
	b.evidence.Write(data)
	return data, nil
}
