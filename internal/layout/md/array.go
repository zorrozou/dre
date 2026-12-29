package md

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

const Algorithm = "md-read/5"

type slot struct {
	input content.View
	disk  *c.MDRecord
	size  int64
}
type array struct {
	desc       c.ViewDescriptor
	layout     c.MDArray
	slots      []slot
	zones      []c.Zone
	ten        tenGeometry
	transition *transition
}

func (a *array) Descriptor() c.ViewDescriptor {
	d := a.desc
	d.Parents = slices.Clone(d.Parents)
	return d
}
func (a *array) Read(ctx context.Context, w c.Span, emit func(content.Piece) error) error {
	if !a.desc.Read.Contains(w) {
		return c.ErrRange
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if a.transition != nil {
		return a.transition.read(ctx, w, emit)
	}
	switch a.layout.Level {
	case 0:
		return a.striped(ctx, w, emit)
	case 1:
		return a.mirror(ctx, w, emit)
	case 10:
		return a.raidTen(ctx, w, emit)
	case 5, 6:
		return a.parity(ctx, w, emit)
	}
	return c.ErrGrant
}

// inputDigest binds the sorted MD probe observations, including every
// selected input ID, window, status and actual superblock digest. This
// does not assert anything about user data outside those observations.
func inputDigest(inputs []c.MDInput) (string, error) {
	if len(inputs) < 1 || len(inputs) > maxSlots {
		return "", c.ErrRange
	}
	for i, m := range inputs {
		if m.ID == "" || i > 0 && inputs[i-1].ID >= m.ID {
			return "", c.ErrRange
		}
	}
	b, err := json.Marshal(inputs)
	if err != nil {
		return "", err
	}
	return hash(b), nil
}

func ValidateOptions(o c.MDOptions) error {
	if x := o.InputsSHA256; x != "" && (!hexText(x, 64) || strings.ToLower(x) != x || o.Array == "") {
		return c.ErrRange
	}
	if o.Array != "" {
		b, e := hex.DecodeString(o.Array)
		if e != nil || len(b) != 16 || strings.ToLower(o.Array) != o.Array {
			return c.ErrRange
		}
	}
	if len(o.MemberBytes) > maxSlots {
		return c.ErrRange
	}
	for _, n := range o.MemberBytes {
		if n <= 0 || n%512 != 0 {
			return c.ErrRange
		}
	}
	return nil
}

// Open performs metadata discovery on authorized views. If requiredLength
// is nonzero it must agree exactly with the verified layout. No fallback
// probes payload bytes or changes member order to fit the caller's length.
func Open(ctx context.Context, d c.ViewDescriptor, inputs []Input, opt c.MDOptions, requiredLength int64) (content.View, c.Assembly, error) {
	proof := c.Assembly{View: d.ID}
	if d.ID == "" || d.Version == "" || requiredLength < 0 {
		return nil, proof, c.ErrRange
	}
	if e := ValidateOptions(opt); e != nil {
		return nil, proof, e
	}
	inv, e := Inspect(ctx, inputs)
	if e != nil {
		return nil, proof, e
	}
	readers := map[string]content.View{}
	for _, m := range inputs {
		readers[m.ID] = m.View
	}
	return resolve(d, readers, inv, opt, requiredLength)
}
func resolve(d c.ViewDescriptor, readers map[string]content.View, inv c.MDInventory, opt c.MDOptions, requiredLength int64) (content.View, c.Assembly, error) {
	proof := c.Assembly{View: d.ID, Inventory: inv}
	if opt.InputsSHA256 != "" {
		seal, err := inputDigest(inv.Inputs)
		if err != nil || seal != opt.InputsSHA256 {
			return nil, proof, c.ErrIdentity
		}
	}
	var set *c.MDArray
	for i := range inv.Arrays {
		x := &inv.Arrays[i]
		if opt.Array != "" && x.Array != opt.Array {
			continue
		}
		if set != nil {
			return nil, proof, fmt.Errorf("%w: multiple MD arrays, pin an array UUID", c.ErrGrant)
		}
		set = x
	}
	if set == nil {
		return nil, proof, fmt.Errorf("%w: no matching Linux MD metadata", c.ErrGrant)
	}
	proof.Array, proof.Level = set.Array, set.Level
	if opt.Events != 0 && opt.Events != set.Events {
		return nil, proof, c.ErrIdentity
	}
	if set.Status == "ambiguous" || set.Status == "unsupported" {
		return nil, proof, fmt.Errorf("%w: unsafe MD member set (%s)", c.ErrGrant, set.Status)
	}
	a := &array{desc: d, layout: *set, slots: make([]slot, len(set.Members))}
	a.layout.Members = slices.Clone(set.Members)
	records := map[string]*c.MDRecord{}
	for _, m := range inv.Inputs {
		if m.Status != "identified" {
			continue
		}
		for _, p := range m.Probes {
			if p.Record != nil && p.Record.Array == set.Array {
				records[m.ID] = p.Record
			}
		}
	}
	for i, name := range set.Members {
		if name == "" {
			continue
		}
		rec := records[name]
		if rec == nil || rec.Slot != i || readers != nil && readers[name] == nil || !usableMember(rec) || len(rec.Issues) > 0 {
			return nil, proof, c.ErrIdentity
		}
		own := *rec
		a.slots[i] = slot{input: readers[name], disk: &own, size: rec.Data.Length}
	}
	return a.configure(opt, requiredLength, proof)
}

// Proposal computes a size with the runtime mapper without supplying
// readers or exposing a usable view. The caller provides only the selected
// direct or partition inputs in ID order, from a checked job snapshot.
// A degraded array requires all missing slot numbers, in increasing order.
func Proposal(set c.MDArray, inputs []c.MDInput, missing ...int) (c.MDOptions, int64, error) {
	opt, geometry, err := proposalGeometry(set, inputs, missing)
	return opt, geometry.Length, err
}

// Reuse the same slot, layout and tolerance checks for composition and
// runtime isolation of logical volumes on the same PV.
func proposalGeometry(set c.MDArray, inputs []c.MDInput, missing []int) (c.MDOptions, c.Assembly, error) {
	var zero c.MDOptions
	if !exactSlots(set, len(inputs), missing) || !set.Clean || len(set.Issues) != 0 || len(set.Excluded) != 0 {
		return zero, c.Assembly{}, c.ErrGrant
	}
	seal, err := inputDigest(inputs)
	if err != nil {
		return zero, c.Assembly{}, err
	}
	opt := c.MDOptions{Array: set.Array, Events: set.Events, InputsSHA256: seal}
	if err := ValidateOptions(opt); err != nil {
		return zero, c.Assembly{}, err
	}
	a := &array{layout: set, slots: make([]slot, len(set.Members))}
	for _, m := range inputs {
		if m.Status != "identified" {
			return zero, c.Assembly{}, c.ErrGrant
		}
		found := false
		for _, p := range m.Probes {
			if p.Status == "absent" {
				continue
			}
			r := p.Record
			if found || p.Status != "valid" || r == nil || r.Array != set.Array || r.Change != nil || !r.Clean || r.Events != set.Events ||
				r.Slot < 0 || r.Slot >= len(a.slots) || set.Members[r.Slot] != m.ID || r.Role != "active" || len(r.Issues) != 0 ||
				r.Count != len(a.slots) || r.Created != set.Created || r.Level != set.Level || r.Layout != set.Layout || r.Chunk != set.Chunk ||
				r.Component != set.Component || p.Version != set.Version || !validPartitionRecord(r, c.Span{Length: m.Size}) {
				return zero, c.Assembly{}, c.ErrGrant
			}
			a.slots[r.Slot] = slot{disk: r, size: r.Data.Length}
			found = true
		}
		if !found {
			return zero, c.Assembly{}, c.ErrGrant
		}
	}
	_, proof, err := a.configure(opt, 0, c.Assembly{})
	if err != nil {
		return zero, c.Assembly{}, err
	}
	if len(missing) > 0 && !a.toleratesMissing(len(missing)) {
		return zero, c.Assembly{}, c.ErrGrant
	}
	return opt, proof, nil
}

// CheckStaticProof checks whether every input contributed to a single
// static, clean, fully addressable array. Confirm every zone boundary
// and slot rotation, not just the combined usable length. No disk reads.
func CheckStaticProof(p c.Assembly) error {
	if len(p.Regions) != 0 || len(p.Inventory.Arrays) != 1 || p.Array == "" || p.Length <= 0 {
		return c.ErrGrant
	}
	set := p.Inventory.Arrays[0]
	if set.Array != p.Array || set.Level != p.Level {
		return c.ErrGrant
	}
	var missing []int
	for i, name := range set.Members {
		if name == "" {
			missing = append(missing, i)
		}
	}
	_, geometry, err := proposalGeometry(set, p.Inventory.Inputs, missing)
	if err != nil || p.Length != geometry.Length || !slices.EqualFunc(p.Zones, geometry.Zones, func(a, b c.Zone) bool {
		return a.Span == b.Span && a.Start == b.Start && a.Shift == b.Shift && slices.Equal(a.Slots, b.Slots)
	}) {
		return c.ErrGrant
	}
	return nil
}

// Account for *every* missing slot before doing arithmetic with the
// surviving members. Missing IDs are metadata, never synthetic readers.
func exactSlots(set c.MDArray, inputs int, missing []int) bool {
	if len(set.Members) > maxSlots || inputs <= 0 || len(missing) >= len(set.Members) || len(set.Members)-len(missing) != inputs {
		return false
	}
	if len(missing) == 0 {
		return set.Status == "consistent" && !slices.Contains(set.Members, "")
	}
	if set.Status != "degraded" {
		return false
	}
	i := 0
	for slot, id := range set.Members {
		if id != "" {
			continue
		}
		if i >= len(missing) || missing[i] != slot {
			return false
		}
		i++
	}
	return i == len(missing)
}

// Check redundancy of the layout, not the contents. Bad sectors and
// checksum or mirror conflicts are still handled by the runtime reader.
func (a *array) toleratesMissing(n int) bool {
	switch a.layout.Level {
	case 1:
		return n < len(a.slots)
	case 5, 6:
		return n <= a.layout.Level-4
	case 10:
		// After width logical chunks the starting slot repeats. The physical
		// row advances monotonically. Check both ends of each residue class,
		// including the last incomplete row, without walking a multi-TiB LV.
		g := a.ten
		width := int64(g.width)
		if width <= 0 || g.usable <= 0 {
			return false
		}
		for x := int64(0); x < min(width, g.usable); x++ {
			last := x + (g.usable-1-x)/width*width
			for _, chunk := range []int64{x, last} {
				positions, err := g.locations(chunk)
				if err != nil {
					return false
				}
				present := false
				for _, req := range positions {
					if a.slots[req.slot].disk != nil {
						present = true
						break
					}
				}
				if !present {
					return false
				}
			}
		}
		return true
	default:
		return false
	}
}

func (a *array) configure(opt c.MDOptions, requiredLength int64, proof c.Assembly) (content.View, c.Assembly, error) {
	var e error
	set := &a.layout
	if set.Level != 0 && len(opt.MemberBytes) > 0 {
		return nil, proof, c.ErrGrant
	}
	var size int64
	if a.changing() {
		size, proof.Regions, e = a.prepareTransition()
		if e != nil {
			return nil, proof, e
		}
	} else {
		switch set.Level {
		case 0:
			size, e = a.makeZones(opt.MemberBytes)
			if e != nil {
				return nil, proof, e
			}
			for _, z := range a.zones {
				z.Slots = slices.Clone(z.Slots)
				proof.Zones = append(proof.Zones, z)
			}
		case 1:
			if set.Layout != 0 {
				return nil, proof, fmt.Errorf("%w: unsupported RAID1 layout", c.ErrGrant)
			}
			size = set.Component
		case 10:
			a.ten, size, e = newTen(*set)
			if e != nil {
				return nil, proof, e
			}
		case 5, 6:
			if _, err := parityRow(set.Level, set.Layout, len(a.slots), 0); err != nil {
				return nil, proof, err
			}
			if set.Chunk <= 0 || set.Component%set.Chunk != 0 {
				return nil, proof, fmt.Errorf("%w: incomplete parity stripe", c.ErrRange)
			}
			size, e = checkedSize(set.Component, int64(len(a.slots)-(set.Level-4)))
			if e != nil {
				return nil, proof, e
			}
		default:
			return nil, proof, fmt.Errorf("%w: unsupported MD level %d", c.ErrGrant, set.Level)
		}
	}
	proof.Length = size
	if size <= 0 || requiredLength > 0 && size != requiredLength {
		return nil, proof, fmt.Errorf("%w: MD size %d does not match approved length %d", c.ErrGrant, size, requiredLength)
	}
	a.desc.Read = c.Span{Length: size}
	return a, proof, nil
}

func checkedSize(n, width int64) (int64, error) {
	if n <= 0 || width <= 0 || n > math.MaxInt64/width {
		return 0, c.ErrRange
	}
	return n * width, nil
}
