package layout

import (
	"context"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/layout/md"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type (
	MDInventory = c.MDInventory
	MDInput     = c.MDInput
	MDProbe     = c.MDProbe
	MDRecord    = c.MDRecord
	MDArray     = c.MDArray
)

// InspectMD examines conventional Linux MD metadata windows on separately
// authorized zero-based views. It never assembles an array in the kernel.
func InspectMD(ctx context.Context, inputs map[string]f.View) (MDInventory, error) {
	var members []md.Input
	for name, v := range inputs {
		if v == nil || v.Descriptor().ID != name || !f.ValidText(name, 256) {
			return MDInventory{}, f.ErrRange
		}
		members = append(members, md.Input{ID: name, View: v})
	}
	return md.Inspect(ctx, members)
}
