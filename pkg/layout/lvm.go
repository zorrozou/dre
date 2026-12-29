package layout

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/layout/lvm2"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"slices"
)

type (
	LVMSnapshot       = c.LVMSnapshot
	LVMThin           = c.LVMThin
	LVMOptions        = c.LVMOptions
	LVMAssembly       = c.LVMAssembly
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

// InspectLVMPartitions checks PV labels on complete partitions. The
// explicitly authorized backup input, if any, remains a standalone file.
func InspectLVMPartitions(ctx context.Context, inputs map[string]f.View, sector int64, opts LVMInspectOptions) (LVMInventory, error) {
	if len(inputs) < 1 || len(inputs) > 256 {
		return LVMInventory{}, f.ErrRange
	}
	for name, v := range inputs {
		if v == nil || v.Descriptor().ID != name || !f.ValidText(name, 256) {
			return LVMInventory{}, f.ErrRange
		}
	}
	return lvm2.InspectPartitions(ctx, inputs, sector, opts)
}

// OpenLVM selects an authorized logical volume by metadata. It reads labels
// and referenced metadata, without activation or discovery outside inputs.
func OpenLVM(ctx context.Context, id string, inputs map[string]f.View, options LVMOptions) (f.View, LVMAssembly, error) {
	if id == "" || !f.ValidText(id, 128) || len(inputs) == 0 || len(inputs) > 256 {
		return nil, LVMAssembly{}, f.ErrRange
	}
	var names []string
	for name, v := range inputs {
		if v == nil || name != v.Descriptor().ID || name == id || v.Descriptor().Version == "" || !f.ValidText(name, 256) {
			return nil, LVMAssembly{}, f.ErrRange
		}
		names = append(names, name)
	}
	slices.Sort(names)
	var versions []string
	for _, name := range names {
		versions = append(versions, inputs[name].Descriptor().Version)
	}
	b, e := json.Marshal(struct {
		Names, Versions []string
		Options         LVMOptions
	}{names, versions, options})
	if e != nil {
		return nil, LVMAssembly{}, e
	}
	h := sha256.Sum256(b)
	d := f.Descriptor{ID: id, Parents: names, Version: lvm2.Algorithm + "/" + hex.EncodeToString(h[:]), Kind: "lvm2"}
	return lvm2.Open(ctx, d, inputs, options, 0)
}
