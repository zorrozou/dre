package ext4

import (
	"context"
	"fmt"
	"strings"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

const eaMagic = 0xea020000

// Extended attribute values are relative to the first in-inode entry or
// to the start of an external block. The two origins are not interchangeable.
func overlayAttrs(p []byte, first, base int, out map[string][]byte) error {
	limit := len(p)
	for i := first; ; {
		if i < 0 || i > limit-4 {
			return f.ErrCorrupt
		}
		if u32(p, i) == 0 {
			return nil
		}
		if i > limit-16 {
			return f.ErrCorrupt
		}
		n := int(p[i])
		end := i + 16 + n
		if end > limit {
			return f.ErrCorrupt
		}
		next := (end + 3) &^ 3
		name := string(p[i+16 : end])
		if strings.ContainsRune(name, 0) {
			return f.ErrCorrupt
		}
		offset := base + int(u16(p, i+2))
		length := int64(u32(p, i+8))
		if u32(p, i+4) != 0 {
			return fmt.Errorf("%w: external value inode", f.ErrCorrupt)
		}
		if length > 0 {
			if offset < next+4 || offset%4 != 0 || int64(offset) > int64(len(p))-length {
				return f.ErrCorrupt
			}
			limit = min(limit, offset)
		}
		if strings.HasPrefix(name, "overlay.") && (p[i+1] == 1 || p[i+1] == 4) {
			if !f.ValidText(name, 255) {
				return f.ErrCorrupt
			}
			key := "trusted." + name
			if p[i+1] == 1 {
				key = "user." + name
			}
			if _, dup := out[key]; dup {
				return f.ErrCorrupt
			}
			if length == 0 {
				out[key] = nil
			} else {
				out[key] = append([]byte(nil), p[offset:offset+int(length)]...)
			}
		}
		i = next
	}
}
func (d *disk) attributes(ctx context.Context, in inode) (map[string][]byte, error) {
	b := in.bytes
	out := map[string][]byte{}
	if len(b) > 128 {
		if len(b) < 132 {
			return nil, f.ErrCorrupt
		}
		pos := 128 + int(u16(b, 128))
		if pos%4 != 0 || pos > len(b) {
			return nil, f.ErrCorrupt
		}
		if pos <= len(b)-4 {
			switch u32(b, pos) {
			case 0:
			case eaMagic:
				if e := overlayAttrs(b, pos+4, pos+4, out); e != nil {
					return nil, e
				}
			default:
				return nil, f.ErrCorrupt
			}
		}
	}
	no := int64(u32(b, 104)) | int64(u16(b, 118))<<32
	if no == 0 {
		return out, nil
	}
	if no >= d.blocks || d.metadataBlock(no) {
		return nil, f.ErrCorrupt
	}
	used, err := d.blockUsed(ctx, no)
	if err != nil {
		return nil, err
	}
	if !used {
		return nil, f.ErrCorrupt
	}
	p, err := d.read(ctx, no*d.block, d.block)
	if err != nil {
		return nil, err
	}
	if u32(p, 0) != eaMagic || u32(p, 4) == 0 || u32(p, 4) > 1024 || u32(p, 8) != 1 {
		return nil, f.ErrCorrupt
	}
	var block [8]byte
	le.PutUint64(block[:], uint64(no))
	seed := rawCRC(d.seed, block[:])
	want := u32(p, 16)
	clear(p[16:20])
	if rawCRC(seed, p) != want {
		return nil, fmt.Errorf("%w: attribute block checksum", f.ErrCorrupt)
	}
	if err = overlayAttrs(p, 32, 0, out); err != nil {
		return nil, err
	}
	return out, nil
}
