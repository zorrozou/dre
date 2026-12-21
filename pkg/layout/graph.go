package layout

import (
	"context"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/layout/graph"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Layer is a named mapping over zero-based member views.
type Layer = c.LayerSpec
type UBIOptions = c.UBIOptions
type UBIAssembly = c.UBIAssembly
type UBICopy = c.UBICopy
type UBIDecision = c.UBIDecision
type QCOW2Options = c.QCOW2Options
type NANDOptions = c.NANDOptions
type FlashGeometry = c.FlashGeometry
type FlashMark = c.FlashMark
type ImageAssembly = c.ImageAssembly
type ImageLayer = c.ImageLayer
type BackingImage = c.BackingImage

// Compose constructs a read-only storage graph without reading input bytes.
// Input keys must equal the corresponding descriptor IDs. Every declaration
// must be reachable from target. Physical references survive every mapping.
func Compose(inputs map[string]f.View, layers []Layer, target string) (f.View, []f.Descriptor, error) {
	r, e := graph.Compose(inputs, layers, target)
	return r.Target, r.Descriptors, e
}

// Graph is the resolved view and its actual dependency order. A root with
// no explicit size is narrowed to its verified length by OpenGraph.
type Graph struct {
	UBI    []UBIAssembly
	Images []ImageAssembly
	Target f.View
	Layers []Layer
	Views  []f.Descriptor
	MD     []Assembly
	LVM    []LVMAssembly
}

// OpenGraph accepts only already authorized, immutable, zero-based views.
// It preflights the complete graph without reads and then binds selected
// MD, UBI, QCOW2 and LVM layers. It never opens files or activates any device.
func OpenGraph(ctx context.Context, inputs map[string]f.View, layers []Layer, target string) (Graph, error) {
	r, md, lv, err := graph.Resolve(ctx, inputs, layers, target)
	if err != nil {
		return Graph{}, err
	}
	return Graph{Target: r.Target, Layers: r.Ordered, Views: r.Descriptors, MD: md, LVM: lv, Images: r.Images, UBI: r.UBI}, nil
}

type StripePosition = c.StripePosition
type Coverage = c.Coverage
type Extent = c.Extent

// Trace reads a single authorized byte range and returns its member,
// mapping and reconstruction evidence without retaining payload bytes.
// A successful trace covers the whole range, including any gaps. Split
// the request on ErrBudget. This never returns a truncated success.
func Trace(ctx context.Context, v f.View, w f.Span) (Coverage, error) {
	return content.Trace(ctx, v, w)
}
