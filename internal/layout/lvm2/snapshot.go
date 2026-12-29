package lvm2

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"slices"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

const exceptionLimit = 1 << 20

type exception struct{ chunk, record int64 }

type classicView struct {
	d                           c.ViewDescriptor
	origin, store               content.View
	unit                        int64
	data                        map[int64]exception
	originName, storeName, view string
}

func (v *classicView) Descriptor() c.ViewDescriptor {
	d := v.d
	d.Parents = slices.Clone(d.Parents)
	return d
}

func (v *classicView) Read(ctx context.Context, w c.Span, emit func(content.Piece) error) error {
	if emit == nil || !v.d.Read.Contains(w) {
		return c.ErrRange
	}
	for at := w.Offset; at < w.End(); {
		if e := ctx.Err(); e != nil {
			return e
		}
		chunk, inside := at/v.unit, at%v.unit
		n := min(w.End()-at, v.unit-inside)
		src := v.origin
		step := c.Mapping{View: v.view, Kind: "snapshot-origin", Logical: at, Parent: v.originName, Address: at}
		if ref, ok := v.data[chunk]; ok {
			src = v.store
			step.Kind = "snapshot-cow"
			step.Parent = v.storeName
			step.Address = ref.chunk*v.unit + inside
			step.Table = v.storeName
			step.Record = ref.record
		} else {
			n = v.originLength(chunk, n, w.End()-at)
		}
		if e := content.MappedRead(ctx, src, step, n, emit); e != nil {
			return e
		}
		at += n
	}
	return nil
}

// originLength coalesces only unchanged chunks inside the caller's span.
// COW records keep their own boundaries even at adjacent physical addresses.
// Bound both work before a cancellation point and the request to the parent.
func (v *classicView) originLength(chunk, first, remaining int64) int64 {
	const batch int64 = 1 << 20
	limit := min(remaining, batch)
	if first >= limit {
		return limit
	}
	if len(v.data) == 0 {
		return limit
	}
	n := first
	for next := chunk + 1; n < limit; next++ {
		if _, copied := v.data[next]; copied {
			break
		}
		n += min(v.unit, limit-n)
	}
	return n
}

// Only a complete, terminated table can establish that an unchanged logical
// block may be read from the origin. A gap in a COW payload stays a gap.
func (m *mapper) snapshot(ctx context.Context, store, relation c.LVMVolume) (content.View, error) {
	s := relation.Segments[0]
	origin := m.volumes[s.Origin]
	if !origin.Visible || relation.Size <= 0 || relation.Size > origin.Size || s.Offset != 0 || s.Length != relation.Size || origin.Name == store.Name || relation.Name == store.Name {
		return nil, c.ErrGrant
	}
	for _, lv := range m.proof.Group.LVs {
		for _, r := range lv.Segments {
			if r.Store == origin.Name || r.Origin == origin.Name && r.Kind == "snapshot-merge" || r.Origin == store.Name {
				return nil, c.ErrGrant
			}
		}
	}
	base, e := m.base(ctx, origin, false)
	if e != nil {
		return nil, e
	}
	cow, e := m.base(ctx, store, false)
	if e != nil {
		return nil, e
	}
	info := c.LVMSnapshot{Origin: origin.Name, Store: store.Name, Chunk: s.Unit}
	entries, e := exceptions(ctx, cow, relation.Size, &info)
	if e != nil {
		return nil, fmt.Errorf("snapshot %s: %w", store.Name, e)
	}
	d := m.d
	d.Read = c.Span{Length: relation.Size}
	d.Version = m.d.Version + "/" + m.proof.Group.Digest + "/" + info.TableDigest
	m.proof.Snapshot = &info
	m.proof.Length = relation.Size
	return &classicView{d: d, origin: base, store: cow, unit: s.Unit, data: entries, originName: origin.Name, storeName: store.Name, view: m.d.ID}, nil
}

func exceptions(ctx context.Context, cow content.View, logical int64, proof *c.LVMSnapshot) (map[int64]exception, error) {
	size := cow.Descriptor().Read.Length
	u := proof.Chunk
	if logical < 1 || u < 4096 || u > 16<<20 || u&(u-1) != 0 || size/u < 3 {
		return nil, c.ErrRange
	}
	header, ok, e := content.Exact(ctx, cow, 0, 16)
	if e != nil {
		return nil, e
	}
	if !ok {
		return nil, content.ErrGap
	}
	if u32(header, 0) != 0x70416e53 || u32(header, 4) != 1 || u32(header, 8) != 1 || int64(u32(header, 12))*sector != u {
		return nil, fmt.Errorf("%w: invalid, unsupported or mismatched snapshot store", c.ErrGrant)
	}
	h := sha256.New()
	h.Write(header)
	entries := make(map[int64]exception)
	used := map[int64]bool{}
	stride := u/16 + 1
	count := 1 + (logical-1)/u
	for area := int64(1); area < size/u; area += stride {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		base := area * u
		b, ok, e := content.Exact(ctx, cow, base, u)
		if e != nil {
			return nil, e
		}
		if !ok {
			return nil, content.ErrGap
		}
		proof.Tables++
		h.Write(b)
		done := false
		for i := 0; i < len(b); i += 16 {
			if i%65536 == 0 {
				if e := ctx.Err(); e != nil {
					return nil, e
				}
			}
			old, dst := u64(b, i), u64(b, i+8)
			if dst == 0 {
				if old != 0 {
					return nil, c.ErrCorrupt
				}
				done = true
				continue
			}
			if done || old >= uint64(count) || dst >= uint64(size/u) || dst == 1 || dst > math.MaxInt64 || (int64(dst)-1)%stride == 0 {
				return nil, c.ErrCorrupt
			}
			a, z := int64(old), int64(dst)
			if _, dup := entries[a]; dup || used[z] {
				return nil, c.ErrCorrupt
			}
			if len(entries) >= exceptionLimit {
				return nil, c.ErrBudget
			}
			entries[a] = exception{chunk: z, record: base + int64(i)}
			used[z] = true
		}
		if done {
			proof.Exceptions = len(entries)
			proof.TableDigest = hex.EncodeToString(h.Sum(nil))
			return entries, nil
		}
	}
	return nil, fmt.Errorf("%w: missing end of exception table", c.ErrCorrupt)
}
