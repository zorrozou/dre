package cluster

import (
	"context"
	"fmt"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Device binds an on-disk slot to a member. Size bounds the device's
// declared address space even if the input file has a trailing container.
type Device struct {
	Slot   uint32
	Member string
	Size   int64
}

// Chunk is one normalized fixed-grid entry. Physical is in bytes within
// the named slot, independent of the logical chunk size. Zero, missing and
// unreadable slots must be explicit, with no physical reference.
type Chunk struct {
	Device   uint32
	Physical int64
	State    f.State
	Reason   string
}

// MapChunks validates a complete chunk index and resolves its device slots.
// Repeated locations are permitted for formats with deduplicated payloads.
// A caller must first validate the format's device order, ID, alignment,
// checksums and permission to share bytes. This method reads no media.
func MapChunks(ctx context.Context, v f.Volume, size, unit int64, devices []Device, entries []Chunk) ([]f.Run, error) {
	if ctx == nil || v.ID() == "" || size < 0 || unit <= 0 || len(devices) == 0 {
		return nil, f.ErrRange
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if len(devices) > 4096 || len(entries) > 1<<20 {
		return nil, f.ErrBudget
	}
	n := int64(0)
	if size > 0 {
		n = 1 + (size-1)/unit
	}
	if int64(len(entries)) != n {
		return nil, f.ErrCorrupt
	}
	slots := map[uint32]Device{}
	seen := map[string]bool{}
	absent := map[uint32]bool{}
	for _, d := range devices {
		if _, ok := slots[d.Slot]; ok || d.Member == "" || seen[d.Member] || !f.ValidText(d.Member, 256) || d.Size < 1 {
			return nil, f.ErrCorrupt
		}
		m, ok := v.Member(d.Member)
		if !ok || d.Size > m.Size {
			return nil, f.ErrRange
		}
		slots[d.Slot] = d
		seen[d.Member] = true
		absent[d.Slot] = m.View == nil
	}
	var out []f.Run
	for i, x := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		pos := int64(i) * unit
		r := f.Run{Span: f.Span{Offset: pos, Length: min(unit, size-pos)}, State: x.State, Reason: x.Reason}
		if !f.ValidText(x.Reason, 1024) {
			return nil, f.ErrCorrupt
		}
		switch x.State {
		case f.Data:
			d, ok := slots[x.Device]
			if !ok || x.Physical < 0 || x.Physical > d.Size-r.Length {
				return nil, f.ErrCorrupt
			}
			if absent[x.Device] {
				r.State = f.Missing
				r.Reason = fmt.Sprintf("device slot %d member %s at byte %d missing", x.Device, d.Member, x.Physical)
			} else {
				r.Member = d.Member
				r.Physical = x.Physical
			}
		case f.Zero, f.Missing, f.Unreadable:
			if r.Reason == "" || x.Device != 0 || x.Physical != 0 {
				return nil, f.ErrCorrupt
			}
		default:
			return nil, f.ErrCorrupt
		}
		if len(out) > 0 {
			prev := &out[len(out)-1]
			if prev.State == r.State && prev.Member == r.Member && prev.Reason == r.Reason && (r.State != f.Data || prev.Physical+prev.Length == r.Physical) {
				prev.Length += r.Length
				continue
			}
		}
		if len(out) == 32768 {
			return nil, f.ErrBudget
		}
		out = append(out, r)
	}
	return out, ctx.Err()
}
