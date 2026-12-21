package content

import (
	"context"
	"encoding/json"
	"slices"

	c "github.com/zorrozou/dre/internal/contracts"
)

// MaterializeUnit retains only a completely verified decode. A filesystem
// header may give an upper bound instead of the actual metadata length.
// The published view ends at the decoder EOF, not the advertised maximum.
func MaterializeUnit(ctx context.Context, v View, id string) (View, int64, error) {
	u, ok := v.(*unitView)
	if !ok || u == nil || id == "" {
		return nil, 0, c.ErrRange
	}
	var p Piece
	err := u.read(ctx, u.d.Read, true, func(got Piece) error { p = got; return nil })
	if err != nil {
		return nil, 0, err
	}
	if !Decoded(p.Extent) || p.Offset != 0 || int64(len(p.Bytes)) != p.Length || p.Decoding.ActualSize != p.Length {
		return nil, 0, c.ErrCorrupt
	}
	p.Bytes = slices.Clone(p.Bytes)
	d := u.Descriptor()
	d.ID = id
	d.Version = "metadata/1/" + id
	d.Read = p.Span
	d.Kind = "metadata-" + p.Decoding.Codec
	evidence, err := json.Marshal(p.Extent)
	if err != nil {
		return nil, 0, err
	}
	cost := int64(len(evidence) + cap(p.Bytes) + len(id) + len(d.Version) + len(d.Kind) + len(d.Parents[0]))
	return &metadataView{d: d, body: p}, cost, nil
}

type metadataView struct {
	d    c.ViewDescriptor
	body Piece
}

func (m *metadataView) Descriptor() c.ViewDescriptor {
	d := m.d
	d.Parents = slices.Clone(d.Parents)
	return d
}
func (m *metadataView) Read(ctx context.Context, w c.Span, emit func(Piece) error) error {
	if !m.d.Read.Contains(w) || emit == nil {
		return c.ErrRange
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	proof, _, err := ownedTrace(m.body.Extent)
	if err != nil {
		return err
	}
	proof.Span = w
	proof.Decoding.OutputOffset = w.Offset
	// The consumer may reuse or mutate the callback buffers. Never hand out
	// the page cache itself, including nested mappings or RAID provenance.
	return emit(Piece{Extent: proof, Bytes: slices.Clone(m.body.Bytes[w.Offset:w.End()])})
}
