package flash

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// BlockLayout describes equal logical units with an optional short tail.
// Image and Volume are the exact domains supplied to Choose.
type BlockLayout struct {
	Image, Volume, Kind string
	Unit, Length        int64
}

// BlockRef addresses a single possible owner on an authorized source.
// Record and Address refer to the header and payload respectively.
type BlockRef struct {
	Candidate
	Address, Record int64
}

type ownership struct {
	choice          Choice
	address, record int64
}

// Blocks is immutable. Sparse logical IDs never allocate entire empty ranges.
type Blocks struct {
	d        f.Descriptor
	src      f.View
	spec     BlockLayout
	selected map[uint64]ownership
}

// NewBlocks binds address choices to a specific parent and immutable domain.
// The driver checks all on-media rules including order, data sizes, integrity,
// and self-overlap of metadata before constructing these references.
func NewBlocks(ctx context.Context, id string, parent f.View, s BlockLayout, refs []BlockRef) (*Blocks, error) {
	if ctx == nil || parent == nil || s.Unit < 1 || s.Length < 1 {
		return nil, f.ErrRange
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(refs) > 1<<17 {
		return nil, f.ErrBudget
	}
	pd := parent.Descriptor()
	if !pd.Read.Valid() || pd.Read.Offset != 0 || pd.ID == id || !f.ValidText(pd.Version, 512) || pd.Version == "" {
		return nil, f.ErrRange
	}
	for _, x := range []string{id, s.Image, s.Volume, s.Kind, pd.ID} {
		if x == "" || !f.ValidText(x, 256) {
			return nil, f.ErrRange
		}
	}
	if strings.ContainsAny(s.Kind, "/\x00") || len(s.Kind) > 64 {
		return nil, f.ErrRange
	}
	b := &Blocks{src: parent, spec: s, selected: map[uint64]ownership{}}
	owners := map[uint64][]Candidate{}
	addr := map[int64]BlockRef{}
	maxKey := uint64((s.Length - 1) / s.Unit)
	for _, r := range refs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if r.Key.Image != s.Image || r.Key.Volume != s.Volume || r.Key.Logical > maxKey {
			return nil, f.ErrCorrupt
		}
		if _, ok := addr[r.Physical]; ok {
			return nil, f.ErrCorrupt
		}
		n := min(s.Unit, s.Length-int64(r.Key.Logical)*s.Unit)
		if r.Record < 0 || r.Record >= pd.Read.Length || !pd.Read.Contains(f.Span{Offset: r.Address, Length: n}) {
			return nil, f.ErrRange
		}
		addr[r.Physical] = r
		owners[r.Key.Logical] = append(owners[r.Key.Logical], r.Candidate)
	}
	h := sha256.New()
	enc := json.NewEncoder(h)
	if err := enc.Encode(struct {
		ID     string
		Layout BlockLayout
		Parent f.Descriptor
	}{id, s, pd}); err != nil {
		return nil, err
	}
	keys := make([]uint64, 0, len(owners))
	for k := range owners {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		pick, e := Choose(ctx, Key{s.Image, s.Volume, k}, owners[k])
		if e != nil {
			return nil, e
		}
		for _, item := range pick.Observed {
			if e = enc.Encode(addr[item.Physical]); e != nil {
				return nil, e
			}
		}
		slot := ownership{choice: pick}
		if pick.State == Present {
			r := addr[pick.Winner.Physical]
			slot.address = r.Address
			slot.record = r.Record
		}
		b.selected[k] = slot
	}
	b.d = f.Descriptor{ID: id, Kind: s.Kind, Parents: []string{pd.ID}, Version: "blocks/1/" + hex.EncodeToString(h.Sum(nil)), Read: f.Span{Length: s.Length}}
	return b, ctx.Err()
}
func (b *Blocks) Descriptor() f.Descriptor { d := b.d; d.Parents = slices.Clone(d.Parents); return d }

// Decision returns an independent copy of the evidence, including ties.
func (b *Blocks) Decision(logical uint64) (Choice, error) {
	if b == nil || logical > uint64((b.spec.Length-1)/b.spec.Unit) {
		return Choice{}, f.ErrRange
	}
	c := b.selected[logical].choice
	c.Observed = slices.Clone(c.Observed)
	return c, nil
}
func (b *Blocks) Read(ctx context.Context, w f.Span, emit func(f.Piece) error) error {
	if b == nil || ctx == nil || emit == nil || !b.d.Read.Contains(w) {
		return f.ErrRange
	}
	for pos := w.Offset; pos < w.End(); {
		if e := ctx.Err(); e != nil {
			return e
		}
		idx, delta := pos/b.spec.Unit, pos%b.spec.Unit
		n := min(w.End()-pos, b.spec.Unit-delta)
		slot := b.selected[uint64(idx)]
		m := f.Mapping{View: b.d.ID, Kind: "flash-" + b.d.Kind, Logical: pos}
		var e error
		if slot.choice.State == Present {
			m.Parent = b.d.Parents[0]
			m.Table = m.Parent
			m.Record = slot.record
			m.Address = slot.address + delta
			if slot.choice.Reverted {
				m.Kind += "-reverted"
			}
			e = content.MappedRead(ctx, b.src, m, n, emit)
		} else {
			reason := "unmapped"
			switch slot.choice.State {
			case Revoked:
				reason = "revoked"
			case Conflict:
				reason = "conflict"
			case Unavailable:
				reason = "unavailable"
			}
			m.Kind += "-" + reason
			e = content.MappedVirtual(ctx, m, n, c.Missing, "logical block "+reason, emit)
		}
		if e != nil {
			return e
		}
		pos += n
	}
	return ctx.Err()
}
