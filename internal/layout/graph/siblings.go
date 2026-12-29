package graph

import (
	"fmt"
	"slices"
	"strings"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/layout/lvm2"
)

// Approved volumes can use the same physical storage only if they are
// direct siblings. In particular a second slice around a restricted primary
// or a snapshot with an origin in that primary does not qualify.
func siblingGroups(roots []string, specs map[string]c.LayerSpec, all map[string]content.View, r *Resolver) (map[string]string, error) {
	owner := map[string]string{}
	groups := map[string][]string{}
	for _, id := range roots {
		owner[id] = id
		s := specs[id]
		if s.Kind != "lvm2" || s.LVM == nil || s.Length <= 0 || s.LVM.Backup != "" {
			continue
		}
		// Parents are canonical and identifiers cannot contain NUL.
		key := strings.Join(s.Inputs, "\x00")
		groups[key] = append(groups[key], id)
	}
	for _, root := range roots {
		if owner[root] != root {
			continue
		}
		s := specs[root]
		if s.Kind != "lvm2" || s.LVM == nil || s.LVM.Backup != "" {
			continue
		}
		group := groups[strings.Join(s.Inputs, "\x00")]
		if len(group) < 2 {
			continue
		}
		if r == nil {
			return nil, c.ErrGrant
		}
		if len(group) > 64 {
			return nil, c.ErrBudget
		}
		// Establish a one-to-one correspondence between inputs and PV
		// address spaces. Nested or re-used leaves cannot pass this check.
		leaves := map[string]bool{}
		rows := map[string]int64{}
		for _, id := range s.Inputs {
			parents := []string{id}
			if layer, ok := specs[id]; ok {
				if layer.Kind != "md" || layer.Length <= 0 {
					return nil, c.ErrGrant
				}
				parents = layer.Inputs
				if r.Context != nil {
					i := slices.IndexFunc(r.Assemblies, func(a c.Assembly) bool { return a.View == id })
					if i < 0 {
						return nil, c.ErrGrant
					}
					width, err := siblingRow(layer, r.Assemblies[i])
					if err != nil {
						return nil, err
					}
					if width > 0 {
						rows[id] = width
					}
				}
			}
			for _, p := range parents {
				if leaves[p] || all[p] == nil || all[p].Descriptor().Kind != "member" {
					return nil, c.ErrGrant
				}
				leaves[p] = true
			}
		}
		var proofs []c.LVMAssembly
		names := map[string]bool{}
		known := map[string]bool{}
		var vg, digest string
		var sequence uint64
		for _, id := range group {
			opt := specs[id].LVM
			if names[opt.LV] || opt.ID != "" && known[opt.ID] ||
				opt.VG != "" && vg != "" && vg != opt.VG ||
				opt.Sequence != 0 && sequence != 0 && sequence != opt.Sequence ||
				opt.Digest != "" && digest != "" && digest != opt.Digest {
				return nil, fmt.Errorf("%w: ambiguous or incompatible sibling LVM declarations", c.ErrGrant)
			}
			names[opt.LV] = true
			known[opt.ID] = true
			if opt.VG != "" {
				vg = opt.VG
			}
			if opt.Sequence != 0 {
				sequence = opt.Sequence
			}
			if opt.Digest != "" {
				digest = opt.Digest
			}
			if r.Context != nil {
				i := slices.IndexFunc(r.LVM, func(a c.LVMAssembly) bool { return a.View == id })
				if i < 0 {
					return nil, c.ErrIdentity
				}
				proofs = append(proofs, r.LVM[i])
			}
			owner[id] = root
		}
		if r.Context != nil {
			if e := lvm2.CheckSeparateRows(r.Context, s.Inputs, proofs, rows); e != nil {
				return nil, fmt.Errorf("sibling LVM volumes: %w", e)
			}
		}
	}
	return owner, nil
}
