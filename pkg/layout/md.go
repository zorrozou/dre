package layout

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/layout/md"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"slices"
)

type (
	MDOptions   = c.MDOptions
	Assembly    = c.Assembly
	Zone        = c.Zone
	MDInventory = c.MDInventory
	MDInput     = c.MDInput
	MDProbe     = c.MDProbe
	MDRecord    = c.MDRecord
	MDArray     = c.MDArray
	MDChange    = c.MDChange
	MDRegion    = c.MDRegion
)

// InspectMD examines conventional Linux MD metadata windows on separately
// authorized zero-based views. It never assembles an array in the kernel.
func InspectMD(ctx context.Context, inputs map[string]f.View) (MDInventory, error) {
	return inspectMD(ctx, inputs, 0, false)
}

// InspectMDPartitions probes complete partitions on each authorized
// zero-based disk. Pass 0 for GPT detection and the MBR 512-byte default.
// No raw disk fallback or implicit recovery authorization is provided.
func InspectMDPartitions(ctx context.Context, inputs map[string]f.View, sector int64) (MDInventory, error) {
	return inspectMD(ctx, inputs, sector, true)
}

func inspectMD(ctx context.Context, inputs map[string]f.View, sector int64, discover bool) (MDInventory, error) {
	if len(inputs) == 0 || len(inputs) > 256 {
		return MDInventory{}, f.ErrRange
	}
	var members []md.Input
	for name, v := range inputs {
		if v == nil || v.Descriptor().ID != name || !f.ValidText(name, 256) {
			return MDInventory{}, f.ErrRange
		}
		members = append(members, md.Input{ID: name, View: v})
	}
	if discover {
		return md.InspectPartitions(ctx, members, sector)
	}
	return md.Inspect(ctx, members)
}

// OpenMD reads only MD metadata before returning a zero-based read-only
// view. The caller supplies already authorized member views. Failures can
// still return an inventory describing why automatic selection stopped.
func OpenMD(ctx context.Context, id string, inputs map[string]f.View, options MDOptions) (f.View, Assembly, error) {
	if id == "" || !f.ValidText(id, 128) || len(inputs) == 0 || len(inputs) > 256 {
		return nil, Assembly{}, f.ErrRange
	}
	var names []string
	for name, v := range inputs {
		if v == nil || name != v.Descriptor().ID || name == id || v.Descriptor().Version == "" || !f.ValidText(name, 256) {
			return nil, Assembly{}, f.ErrRange
		}
		names = append(names, name)
	}
	slices.Sort(names)
	var members []md.Input
	var versions []string
	for _, name := range names {
		members = append(members, md.Input{ID: name, View: inputs[name]})
		versions = append(versions, inputs[name].Descriptor().Version)
	}
	b, e := json.Marshal(struct {
		Names, Versions []string
		Options         MDOptions
	}{names, versions, options})
	if e != nil {
		return nil, Assembly{}, e
	}
	h := sha256.Sum256(b)
	d := f.Descriptor{ID: id, Parents: names, Version: md.Algorithm + "/" + hex.EncodeToString(h[:]), Kind: "md"}
	return md.Open(ctx, d, members, options, 0)
}
