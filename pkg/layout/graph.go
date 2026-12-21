package layout

import (
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/layout/graph"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Layer is a named mapping over zero-based member views.
type Layer = c.LayerSpec

// Compose constructs a read-only storage graph without reading input bytes.
// Input keys must equal the corresponding descriptor IDs. Every declaration
// must be reachable from target. Physical references survive every mapping.
func Compose(inputs map[string]f.View, layers []Layer, target string) (f.View, []f.Descriptor, error) {
	r, e := graph.Compose(inputs, layers, target)
	return r.Target, r.Descriptors, e
}
