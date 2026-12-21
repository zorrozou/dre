// Package inventory binds offline, versioned objects to authorized byte
// ranges. It never opens paths, inventories live clusters or chooses a
// latest version. Namespace and collection authenticity belong to the caller.
package inventory

import (
	"context"
	"encoding/hex"
	"slices"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	h "github.com/zorrozou/dre/pkg/history"
)

// Key identifies bytes within a specific snapshot. RawHex is the canonical
// hex encoding of an opaque name, never a host pathname.
type Key struct {
	Pool    string
	RawHex  string
	Version string
}

func NewKey(pool string, raw []byte, version string) (Key, error) {
	if len(raw) == 0 || len(raw) > 1024 {
		return Key{}, f.ErrRange
	}
	k := Key{Pool: pool, RawHex: hex.EncodeToString(raw), Version: version}
	if !valid(k) {
		return Key{}, f.ErrRange
	}
	return k, nil
}
func valid(k Key) bool {
	if k.Pool == "" || k.Version == "" || !f.ValidText(k.Pool, 1024) || !f.ValidText(k.Version, 1024) || len(k.RawHex) == 0 || len(k.RawHex) > 2048 || len(k.RawHex)%2 != 0 {
		return false
	}
	for _, x := range k.RawHex {
		if !(x >= '0' && x <= '9' || x >= 'a' && x <= 'f') {
			return false
		}
	}
	return true
}

// Location is a complete contiguous object inside one authorized member.
// A driver can supply a pre-mapped view for a physically fragmented member.
type Location struct {
	Member, Version string
	Offset          int64
}
type Entry struct {
	Key        Key
	State      h.State
	Size, Unit int64
	Copies     []Location
}

type Manifest struct {
	vol      f.Volume
	snapshot string
	items    map[Key]Entry
}

// New accepts explicit deletion and loss markers. Present empty objects
// have no copies or verification units. A missing key stays absent.
func New(ctx context.Context, v f.Volume, snapshot string, in []Entry) (*Manifest, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if v.ID() == "" || snapshot == "" || !f.ValidText(snapshot, 1024) {
		return nil, f.ErrRange
	}
	if len(in) > 1<<18 {
		return nil, f.ErrBudget
	}
	m := &Manifest{vol: v, snapshot: snapshot, items: make(map[Key]Entry, len(in))}
	var total int
	for _, x := range in {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		if !valid(x.Key) || x.Size < 0 || x.State < h.Present || x.State > h.Unavailable {
			return nil, f.ErrRange
		}
		if _, seen := m.items[x.Key]; seen {
			return nil, f.ErrCorrupt
		}
		if x.State != h.Present || x.Size == 0 {
			if x.Size != 0 || x.Unit != 0 || len(x.Copies) != 0 {
				return nil, f.ErrRange
			}
		} else {
			if x.Unit <= 0 || len(x.Copies) == 0 {
				return nil, f.ErrRange
			}
			total += len(x.Copies)
			if total > 1<<20 || len(x.Copies) > 64 || x.Unit > 16<<20 || min(x.Unit, x.Size) > (64<<20)/int64(len(x.Copies)) {
				return nil, f.ErrBudget
			}
			for i, c := range x.Copies {
				member, ok := v.Member(c.Member)
				if !ok || member.Version != c.Version || c.Offset < 0 || c.Offset > member.Size-x.Size {
					return nil, f.ErrRange
				}
				for _, prev := range x.Copies[:i] {
					if c.Member == prev.Member && c.Offset < prev.Offset+x.Size && prev.Offset < c.Offset+x.Size {
						return nil, f.ErrCorrupt
					}
				}
			}
		}
		x.Copies = slices.Clone(x.Copies)
		m.items[x.Key] = x
	}
	return m, nil
}

func (m *Manifest) Lookup(k Key) (Entry, error) {
	if m == nil || m.snapshot == "" || !valid(k) {
		return Entry{}, f.ErrRange
	}
	x, ok := m.items[k]
	if !ok {
		return Entry{Key: k, State: h.Absent}, nil
	}
	x.Copies = slices.Clone(x.Copies)
	return x, nil
}

// Part maps the given logical file interval into one exact object version.
type Part struct {
	f.Span
	Key          Key
	ObjectOffset int64
}

// Result separates the entire checked object unit from the file slice.
// Copies use object offsets. Run uses file offsets. Only Present carries data.
type Result struct {
	Snapshot string
	Part     Part
	Checked  f.Span
	State    h.State
	Copies   []f.ReplicaProof
	Run      f.Run
}

// Check validates a full object checksum unit for a single replica against
// independently authenticated metadata. Reject a copy with a reason. An error
// aborts the entire batch. Source.Span is object-relative.
type Check func(ctx context.Context, key Key, source f.Run, data []byte) (string, error)

// Resolve is bounded to one continuous file window. The caller must name
// every portion explicitly. A missing exact version is never replaced by a
// different key or zero. All sizes and budgets are checked before any I/O.
func (m *Manifest) Resolve(ctx context.Context, window f.Span, in []Part, verify Check) ([]Result, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if m == nil || m.snapshot == "" || !window.Valid() || len(in) == 0 || verify == nil {
		return nil, f.ErrRange
	}
	if len(in) > 65536 {
		return nil, f.ErrBudget
	}
	pos := window.Offset
	var out []Result
	var work int64
	var count int
	for _, p := range in {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		obj := f.Span{Offset: p.ObjectOffset, Length: p.Length}
		if !valid(p.Key) || !obj.Valid() || p.Offset != pos || !window.Contains(p.Span) {
			return nil, f.ErrRange
		}
		x := m.items[p.Key]
		pos = p.End()
		if x.State != h.Present {
			if len(out) >= 65536 {
				return nil, f.ErrBudget
			}
			why := map[h.State]string{h.Absent: "object version not listed", h.Revoked: "object version removed", h.Unavailable: "object version unavailable"}[x.State]
			out = append(out, Result{Snapshot: m.snapshot, Part: p, State: x.State, Run: f.Run{Span: p.Span, State: f.Missing, Reason: why}})
			continue
		}
		if obj.End() > x.Size {
			return nil, f.ErrRange
		}
		for left := p.Length; left > 0; {
			if e := ctx.Err(); e != nil {
				return nil, e
			}
			start := p.ObjectOffset - p.ObjectOffset%x.Unit
			unit := f.Span{Offset: start, Length: min(x.Unit, x.Size-start)}
			count += len(x.Copies)
			if count > 1<<18 || len(out) >= 65536 || unit.Length > ((64<<20)-work)/int64(len(x.Copies)) {
				return nil, f.ErrBudget
			}
			work += unit.Length * int64(len(x.Copies))
			p.Length = min(left, unit.End()-p.ObjectOffset)
			out = append(out, Result{Snapshot: m.snapshot, Part: p, Checked: unit})
			p.ObjectOffset += p.Length
			p.Offset += p.Length
			left -= p.Length
		}
	}
	if pos != window.End() {
		return nil, f.ErrRange
	}
	for i := range out {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		r := &out[i]
		if !r.Checked.Valid() {
			continue
		}
		x := m.items[r.Part.Key]
		copies := make([]f.Run, len(x.Copies))
		for j, c := range x.Copies {
			copies[j] = f.Run{Span: r.Checked, Member: c.Member, Physical: c.Offset + r.Checked.Offset, State: f.Data}
		}
		set, e := m.vol.ReadReplicas(ctx, r.Checked, copies, func(c context.Context, src f.Run, b []byte) (string, error) { return verify(c, x.Key, src, b) })
		if e != nil {
			return nil, e
		}
		r.Copies = set.Proofs
		r.Run = f.Run{Span: r.Part.Span, State: f.Missing}
		switch {
		case set.Conflict:
			r.State = h.Conflict
			r.Run.Reason = "object replicas disagree"
		case set.Usable == 0:
			r.State = h.Unavailable
			r.Run.Reason = "no verified object replica"
		default:
			r.State = h.Present
			r.Run = f.Run{Span: r.Part.Span, Member: set.Source.Member, Physical: set.Source.Physical + (r.Part.ObjectOffset - r.Checked.Offset), State: f.Data}
		}
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	return out, nil
}
