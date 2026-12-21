package history

import (
	"context"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// AddressKind specifies which (if any) map a block reference uses.
type AddressKind uint8

const (
	// Virtual uses the last change no later than the selected commit.
	Virtual AddressKind = iota + 1
	// Ephemeral must occur in the map for that exact checkpoint.
	Ephemeral
	// Physical numbers name blocks directly, including block zero.
	Physical
)

// ObjectID keeps container, volume and tree namespaces distinct. Set
// Member and Count ONLY on physical references. Count is in blocks.
type ObjectID struct {
	Space  string
	Kind   AddressKind
	Number uint64
	Member string
	Count  uint64
}

// Destination is an authenticated mapping in a single member. Until is a
// normalized EXCLUSIVE end rank for a virtual block's lifetime. Zero means
// open-ended. Later records supersede it, even if subsequently revoked.
type Destination struct {
	Member       string
	Block, Count uint64
	Until        uint64
}

type ObjectRecord = Record[ObjectID, Destination]

// ObjectMap resolves references without changing the view of either the
// source or the metadata. Mapping records and physical IDs are supplied by
// the format parser, never inferred from the bytes at an unrelated address.
type ObjectMap struct {
	vol  f.Volume
	unit int64
	snap Snapshot[ObjectID, Destination]
}

// Address includes the order of the mapping record as well as the selected
// checkpoint. Physical references use the checkpoint rank, not a birth time.
// State==Present means an address is known, not that bytes there are intact.
type Address struct {
	ObjectRecord
	At    Stamp
	Bytes f.Span
}

func (m ObjectMap) span(d Destination) (f.Span, error) {
	member, ok := m.vol.Member(d.Member)
	if !ok {
		return f.Span{}, f.ErrRange
	}
	return f.Block(f.Span{Length: member.Size}, d.Block, d.Count, m.unit)
}
func indirect(id ObjectID) bool {
	return (id.Kind == Virtual || id.Kind == Ephemeral) && id.Count == 0 && id.Member == "" && id.Space != "" && f.ValidText(id.Space, 256)
}

// NewObjectMap binds a single immutable address map to an authenticated
// checkpoint. The caller must already have validated map provenance and
// sorted native counters into one unbroken timeline. Build a separate map
// when changing the checkpoint or using a different logical block size.
func NewObjectMap[T comparable](ctx context.Context, v f.Volume, unit int64, pin Pin[T], in []ObjectRecord) (*ObjectMap, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if unit <= 0 || v.ID() == "" || pin.State() != Present {
		return nil, f.ErrRange
	}
	if len(in) > 1<<20 {
		return nil, f.ErrBudget
	}
	m := &ObjectMap{vol: v, unit: unit}
	for _, r := range in {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		if !indirect(r.Key) {
			return nil, f.ErrRange
		}
		if r.State != Present {
			if r.Value != (Destination{}) {
				return nil, f.ErrRange
			}
			continue
		}
		if r.Value.Until != 0 && (r.Key.Kind != Virtual || r.Value.Until <= r.Order) {
			return nil, f.ErrRange
		}
		if _, e := m.span(r.Value); e != nil {
			return nil, e
		}
	}
	ix, e := New(ctx, pin.Window(), in)
	if e != nil {
		return nil, e
	}
	if m.snap, e = Bind(pin, ix); e != nil {
		return nil, e
	}
	return m, nil
}

// Resolve never retries a stale entry, reinterprets an ID of another kind,
// or treats an absent mapping as zero-filled data.
func (m *ObjectMap) Resolve(ctx context.Context, id ObjectID) (Address, error) {
	if e := ctx.Err(); e != nil {
		return Address{}, e
	}
	if m == nil || m.snap.index == nil {
		return Address{}, f.ErrRange
	}
	at := m.snap.Stamp()
	a := Address{At: at}
	if id.Kind == Physical {
		if id.Space != "" || id.Member == "" {
			return Address{}, f.ErrRange
		}
		a.ObjectRecord = ObjectRecord{Key: id, Order: at.Order, State: Present, Value: Destination{Member: id.Member, Block: id.Number, Count: id.Count}}
	} else {
		if !indirect(id) {
			return Address{}, f.ErrRange
		}
		r, e := m.snap.Lookup(ctx, id)
		if e != nil {
			return Address{}, e
		}
		if id.Kind == Ephemeral && r.Order != at.Order {
			r = ObjectRecord{Key: id, State: Absent}
		}
		if r.State == Present && r.Value.Until != 0 && at.Order >= r.Value.Until {
			r.State = Revoked
			r.Value = Destination{}
		}
		a.ObjectRecord = r
	}
	if a.State == Present {
		span, e := m.span(a.Value)
		if e != nil {
			return Address{}, e
		}
		a.Bytes = span
	}
	return a, ctx.Err()
}

// Read returns bytes only after the driver's mandatory verifier approves
// the complete object. Missing metadata has a non-Present state and no
// bytes. An inaccessible body returns ErrGap with its resolved address.
// For larger data extents use Resolve and the normal volume mapping path.
func (m *ObjectMap) Read(ctx context.Context, id ObjectID, verify func(context.Context, Address, []byte) error) (Address, []byte, error) {
	if verify == nil {
		return Address{}, nil, f.ErrRange
	}
	a, e := m.Resolve(ctx, id)
	if e != nil || a.State != Present {
		return a, nil, e
	}
	member, _ := m.vol.Member(a.Value.Member)
	if member.View == nil {
		return a, nil, f.ErrGap
	}
	b, ok, e := f.Exact(ctx, member.View, a.Bytes.Offset, a.Bytes.Length)
	if e != nil {
		return a, nil, e
	}
	if !ok {
		return a, nil, f.ErrGap
	}
	if e = verify(ctx, a, b); e != nil {
		return a, nil, e
	}
	if e = ctx.Err(); e != nil {
		return a, nil, e
	}
	return a, b, nil
}
