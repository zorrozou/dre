package graph

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"slices"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/layout/lvm2"
	"github.com/zorrozou/dre/internal/layout/md"
)

// Resolver is per invocation. A nil context is metadata-free planning.
// Runtime observations must be compared with the checkpoint on replay.
type Resolver struct {
	UBI        []c.UBIAssembly
	NAND       bool
	Images     []c.ImageAssembly
	Context    context.Context
	Assemblies []c.Assembly
	LVM        []c.LVMAssembly
	proofBytes int
	direct     bool
}

func (r *Resolver) mdLayer(d c.ViewDescriptor, s c.LayerSpec, parents []content.View) (content.View, error) {
	if r == nil {
		return nil, fmt.Errorf("%w: use layout.OpenMD for already authorized views", c.ErrGrant)
	}
	if s.Length < 0 || s.Offset != 0 || s.Chunk != 0 {
		return nil, c.ErrRange
	}
	var opt c.MDOptions
	if s.MD != nil {
		opt = *s.MD
	}
	if e := md.ValidateOptions(opt); e != nil {
		return nil, e
	}
	d.Read = c.Span{Length: s.Length}
	if s.Length == 0 {
		// Plan a conservative ceiling without probing metadata. The top-level
		// grant can only contract after the actual array has been identified.
		var bound int64
		add := func(n int64) error {
			if n <= 0 || n > math.MaxInt64-bound {
				return c.ErrRange
			}
			bound += n
			return nil
		}
		if len(opt.MemberBytes) > 0 {
			for _, size := range opt.MemberBytes {
				if e := add(size); e != nil {
					return nil, e
				}
			}
		} else {
			for _, p := range parents {
				if e := add(p.Descriptor().Read.Length); e != nil {
					return nil, e
				}
			}
		}
		d.Read.Length = bound
		d.Kind = "md-ceiling"
	}
	d.Version = version([]string{d.Version, md.Algorithm})
	if r.Context == nil {
		return &View{desc: d}, nil
	}
	if len(r.Assemblies) >= 64 {
		return nil, c.ErrBudget
	}
	var inputs []md.Input
	for _, parent := range parents {
		inputs = append(inputs, md.Input{ID: parent.Descriptor().ID, View: parent})
	}
	v, proof, e := md.Open(r.Context, d, inputs, opt, s.Length)
	if e != nil {
		return nil, e
	}
	if proof.Length > d.Read.Length {
		return nil, fmt.Errorf("%w: array exceeds planned ceiling, supply a checked logical length", c.ErrGrant)
	}
	r.Assemblies = append(r.Assemblies, proof)
	if r.direct {
		d.Kind = s.Kind
		d.Read = c.Span{Length: proof.Length}
		d.Version = version(struct {
			Parent string
			Proof  c.Assembly
		}{d.Version, proof})
		return &View{desc: d, reader: v}, nil
	}
	if s.Length == 0 {
		return &View{desc: d, reader: v}, nil
	}
	return v, nil
}

func cloneLayer(s c.LayerSpec) (c.LayerSpec, error) {
	s.Inputs = slices.Clone(s.Inputs)
	if s.UBI != nil {
		if s.Kind != "ubi" {
			return s, c.ErrGrant
		}
		opt := *s.UBI
		s.UBI = &opt
	}
	if s.NAND != nil {
		if s.Kind != "nand" {
			return s, c.ErrGrant
		}
		opt := *s.NAND
		opt.Marks = slices.Clone(opt.Marks)
		s.NAND = &opt
	}
	if s.QCOW2 != nil {
		if s.Kind != "qcow2" {
			return s, c.ErrGrant
		}
		opt := *s.QCOW2
		opt.Parents = slices.Clone(opt.Parents)
		s.QCOW2 = &opt
	}
	if s.MD != nil {
		if s.Kind != "md" {
			return s, c.ErrGrant
		}
		opt := *s.MD
		opt.MemberBytes = slices.Clone(opt.MemberBytes)
		s.MD = &opt
	}
	if s.LVM != nil {
		if s.Kind != "lvm2" {
			return s, c.ErrGrant
		}
		opt := *s.LVM
		s.LVM = &opt
	}
	if s.Kind == "md" || s.Kind == "lvm2" {
		slices.Sort(s.Inputs)
	}
	return s, nil
}

func (r *Resolver) lvmLayer(d c.ViewDescriptor, s c.LayerSpec, parents []content.View) (content.View, error) {
	if r == nil {
		return nil, fmt.Errorf("%w: use layout.OpenLVM for already authorized views", c.ErrGrant)
	}
	if s.Offset != 0 || s.Length < 0 || s.Chunk != 0 || s.LVM == nil {
		return nil, c.ErrRange
	}
	opt := *s.LVM
	if err := lvm2.ValidateOptions(opt); err != nil {
		return nil, err
	}
	d.Read = c.Span{Length: s.Length}
	input := make(map[string]content.View, len(parents))
	for _, p := range parents {
		info := p.Descriptor()
		input[info.ID] = p
		if s.Length == 0 && info.ID != opt.Backup {
			if info.Read.Length > math.MaxInt64-d.Read.Length {
				return nil, c.ErrRange
			}
			d.Read.Length += info.Read.Length
		}
	}
	if !d.Read.Valid() || opt.Backup != "" && input[opt.Backup] == nil {
		return nil, c.ErrGrant
	}
	if s.Length == 0 {
		d.Kind = "lvm-ceiling"
	}
	d.Version = version([]string{d.Version, lvm2.Algorithm})
	if r.Context == nil {
		return &View{desc: d}, nil
	}
	if len(r.LVM) >= 64 {
		return nil, c.ErrBudget
	}
	v, proof, e := lvm2.Open(r.Context, d, input, opt, s.Length)
	if e != nil {
		return nil, e
	}
	if proof.Length > d.Read.Length {
		return nil, fmt.Errorf("%w: logical volume exceeds ceiling, supply checked length", c.ErrGrant)
	}
	b, e := json.Marshal(proof)
	if e != nil {
		return nil, e
	}
	r.proofBytes += len(b)
	if r.proofBytes > 8<<20 {
		return nil, c.ErrBudget
	}
	r.LVM = append(r.LVM, proof)
	if r.direct {
		d.Kind = s.Kind
		d.Read = c.Span{Length: proof.Length}
		d.Version = version([]string{d.Version, proof.InventoryDigest, proof.Version})
	}
	return &View{desc: d, reader: v}, nil
}

// Resolve runs graph validation without content reads before resolving
// MD, UBI, QCOW2 and LVM metadata on caller-authorized, immutable views. The caller
// sets all physical read limits on these views, never on metadata paths.
func Resolve(ctx context.Context, inputs map[string]content.View, layers []c.LayerSpec, target string) (Result, []c.Assembly, []c.LVMAssembly, error) {
	if ctx == nil {
		return Result{}, nil, nil, c.ErrRange
	}
	if err := ctx.Err(); err != nil {
		return Result{}, nil, nil, err
	}
	before, err := compose(inputs, layers, target, nil, &Resolver{})
	if err != nil {
		return Result{}, nil, nil, err
	}
	live := &Resolver{Context: ctx, direct: true}
	out, err := compose(inputs, before.Ordered, target, nil, live)
	if err != nil {
		return Result{}, nil, nil, err
	}
	if err = ctx.Err(); err != nil {
		return Result{}, nil, nil, err
	}
	// A driver must not silently change the identity or limits of an input
	// during assembly. Only intermediate and target versions may differ.
	if !reflect.DeepEqual(before.Descriptors[:len(inputs)], out.Descriptors[:len(inputs)]) {
		return Result{}, nil, nil, c.ErrIdentity
	}
	out.UBI = live.UBI
	out.Images = live.Images
	return out, live.Assemblies, live.LVM, nil
}
