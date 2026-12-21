package layout

import (
	"context"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/layout/lvm2"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type (
	LVMInspectOptions = c.LVMInspectOptions
	LVMInventory      = c.LVMInventory
	LVMInput          = c.LVMInput
	LVMArea           = c.LVMArea
	LVMCopy           = c.LVMCopy
	LVMGroup          = c.LVMGroup
	LVMPhysical       = c.LVMPhysical
	LVMVolume         = c.LVMVolume
	LVMSegment        = c.LVMSegment
	LVMColumn         = c.LVMColumn
)

// InspectLVM examines authorized PV views. It never opens paths embedded in
// metadata. History requires explicit authorization and is not a recovery source.
func InspectLVM(ctx context.Context, inputs map[string]f.View, opts LVMInspectOptions) (LVMInventory, error) {
	for name, v := range inputs {
		if v == nil || v.Descriptor().ID != name || !f.ValidText(name, 256) {
			return LVMInventory{}, f.ErrRange
		}
	}
	return lvm2.Inspect(ctx, inputs, opts)
}
