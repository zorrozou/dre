package namespace

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type binding struct {
	out      f.Object
	source   *Reference
	conflict bool
}

// Bind builds merged-view objects from verified layer inventories. Files
// must use member offsets from the enclosing volume. Never copy the input
// object's links, which could bypass visibility or the requested root.
// Only a visible path supplies authority to select content. All-hidden and
// unknown entries remain evidence, with no bytes available for export.
func Bind(ctx context.Context, volume string, layers []Layer, files map[Reference]f.Object) ([]f.Object, error) {
	if volume == "" || !f.ValidText(volume, 1024) {
		return nil, f.ErrRange
	}
	rows, err := ComposeContext(ctx, layers)
	if err != nil {
		return nil, err
	}
	return bind(ctx, volume, rows, files)
}

func bind(ctx context.Context, volume string, rows []Resolution, files map[Reference]f.Object) ([]f.Object, error) {
	var order []*binding
	index := map[Reference]*binding{}
	for _, r := range rows {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		if r.Kind != File {
			continue
		}
		b := index[r.Metadata]
		if b == nil {
			obj, ok := files[r.Metadata]
			if !ok || obj.Key != r.Metadata.Key || obj.Status != f.Live || obj.Size < 0 || obj.Unresolved != "" {
				return nil, fmt.Errorf("%w: invalid layer object", f.ErrCorrupt)
			}
			key := obj.Key
			doc, _ := json.Marshal(r.Metadata)
			digest := sha256.Sum256(doc)
			key.Volume = volume
			key.Tree = "layer-" + hex.EncodeToString(digest[:])
			key.StorageVersion = ""
			b = &binding{out: f.Object{Key: key, Status: f.Live, Size: obj.Size, MetadataLayer: r.Metadata.Layer}}
			b.out.Evidence = []f.Finding{{Check: "layer metadata", Result: "bound", Reason: fmt.Sprintf("layer %s, volume %.180s, object %.180s", r.Metadata.Layer, obj.Key.Volume, obj.Key.Object)}}
			index[r.Metadata] = b
			order = append(order, b)
		}
		if len(b.out.Links) >= 1024 {
			return nil, f.ErrBudget
		}
		b.out.Links = append(b.out.Links, f.Link{Path: r.Path, Visibility: r.Visibility, Layer: r.Metadata.Layer, Proven: r.Visibility == f.Visible, Reason: r.Reason})
		if r.Visibility != f.Visible || r.Data == nil {
			continue
		}
		if b.source != nil && *b.source != *r.Data {
			b.conflict = true
		}
		b.source = r.Data
	}
	out := make([]f.Object, 0, len(order))
	totalRuns := 0
	for _, b := range order {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		o := &b.out
		switch {
		case b.conflict:
			o.Unresolved = "visible aliases disagree on the data provider"
		case b.source == nil:
			o.Unresolved = "no visible name with a known data provider"
		default:
			p, ok := files[*b.source]
			if !ok || p.Key != b.source.Key || p.Status != f.Live || p.Unresolved != "" || p.Size != o.Size || (p.Size == 0) != (len(p.Runs) == 0) {
				o.Unresolved = "layer content missing or size mismatch"
				break
			}
			if len(p.Evidence) > 248 || len(p.Runs) > 32768 || len(p.Runs) > 1<<19-totalRuns {
				return nil, f.ErrBudget
			}
			totalRuns += len(p.Runs)
			o.DataLayer = b.source.Layer
			o.Runs = slices.Clone(p.Runs)
			o.Evidence = append(o.Evidence, f.Finding{Check: "layer content", Result: "bound", Reason: fmt.Sprintf("layer %s, volume %.180s, object %.180s", o.DataLayer, p.Key.Volume, p.Key.Object)})
			o.Evidence = append(o.Evidence, p.Evidence...)
		}
		if o.Unresolved != "" && o.Size != 0 {
			o.Runs = []f.Run{{Span: f.Span{Length: o.Size}, State: f.Missing, Reason: o.Unresolved}}
		}
		out = append(out, *o)
	}
	return out, nil
}
