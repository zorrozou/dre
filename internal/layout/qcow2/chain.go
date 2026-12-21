package qcow2

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	h "github.com/zorrozou/dre/pkg/history"
)

// Validate operates only on the planned topology. The backing path inside
// an untrusted image never participates in input selection.
func Validate(opt c.QCOW2Options, inputs []string) error {
	if len(inputs) == 0 || len(inputs) > 16 || len(opt.Parents) != len(inputs)-1 {
		return c.ErrGrant
	}
	for i, p := range opt.Parents {
		if p.ID == "" || p.ID != inputs[i+1] || p.Format != "qcow2" && (p.Format != "raw" || i != len(opt.Parents)-1) {
			return c.ErrGrant
		}
		if len(p.SHA256) != 64 || p.SHA256 != strings.ToLower(p.SHA256) {
			return c.ErrGrant
		}
		if _, e := hex.DecodeString(p.SHA256); e != nil {
			return c.ErrGrant
		}
	}
	return nil
}

func verify(ctx context.Context, v content.View, expected string) error {
	h := sha256.New()
	size := v.Descriptor().Read.Length
	for at := int64(0); at < size; {
		n := min(int64(1<<20), size-at)
		b, ok, e := content.Exact(ctx, v, at, n)
		if e != nil {
			return e
		}
		if !ok {
			return content.ErrGap
		}
		h.Write(b)
		at += n
	}
	if hex.EncodeToString(h.Sum(nil)) != expected {
		return fmt.Errorf("%w: backing image digest", c.ErrIdentity)
	}
	return ctx.Err()
}

type image struct {
	proof   c.ImageAssembly
	d       c.ViewDescriptor
	tip     h.Revision
	lineage *h.Lineage
	layers  map[h.Revision]*table
}

func Open(ctx context.Context, d c.ViewDescriptor, inputs []content.View, opt c.QCOW2Options) (*image, error) {
	if ctx == nil || !d.Read.Valid() || d.Read.Offset != 0 || d.ID == "" || d.Version == "" || len(d.Parents) != len(inputs) {
		return nil, c.ErrRange
	}
	if e := Validate(opt, d.Parents); e != nil {
		return nil, e
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	d.Parents = slices.Clone(d.Parents)
	v := &image{d: d, layers: map[h.Revision]*table{}}
	v.proof.View = d.ID
	budget := &budget{bytes: maxTables, claims: maxClaims, evidence: sha256.New()}
	nodes := make([]h.Branch, 0, len(inputs))
	var prev *table
	for i, src := range inputs {
		if src == nil {
			return nil, c.ErrRange
		}
		desc := src.Descriptor()
		if !desc.Read.Valid() || desc.Read.Offset != 0 || desc.ID != d.Parents[i] || desc.Version == "" {
			return nil, c.ErrIdentity
		}
		kind := "qcow2"
		if i > 0 {
			p := opt.Parents[i-1]
			kind = p.Format
			if !prev.backing || prev.format != "" && kind != prev.format {
				return nil, c.ErrIdentity
			}
			if e := verify(ctx, src, p.SHA256); e != nil {
				return nil, e
			}
		}
		budget.evidence.Reset()
		var t *table
		if kind == "raw" {
			if desc.Read.Length%512 != 0 {
				return nil, c.ErrRange
			}
			t = &table{host: src, header: header{size: desc.Read.Length}}
		} else {
			var e error
			t, e = readTable(ctx, src, budget)
			if e != nil {
				return nil, e
			}
		}
		proof := c.ImageLayer{Input: desc.ID, Format: kind, Version: t.version, Cluster: t.cluster, Length: t.size, Backing: t.backing, Unbound: t.backing && i == len(inputs)-1}
		if i > 0 {
			proof.VerifiedSHA256 = opt.Parents[i-1].SHA256
		}
		if kind == "qcow2" {
			proof.TablesSHA256 = hex.EncodeToString(budget.evidence.Sum(nil))
		}
		v.proof.Layers = append(v.proof.Layers, proof)
		ref := h.Revision{Domain: d.ID, ID: desc.ID, At: h.Stamp{Timeline: d.Version, Order: 1}}
		if i == 0 {
			if t.size != d.Read.Length {
				return nil, fmt.Errorf("%w: expected guest length", c.ErrIdentity)
			}
			v.tip = ref
		} else {
			nodes[i-1].Parent = ref
		}
		nodes = append(nodes, h.Branch{Ref: ref, State: h.Present, Source: desc.ID})
		v.layers[ref] = t
		prev = t
	}
	if prev.backing {
		// The edge is known but there is no grant for the referenced image.
		nodes[len(nodes)-1].Parent = h.Revision{Domain: d.ID, ID: "/missing", At: nodes[0].Ref.At}
	}
	var e error
	v.lineage, e = h.NewLineage(ctx, nodes, 17)
	if e != nil {
		return nil, e
	}
	return v, nil
}
func (v *image) Proof() c.ImageAssembly { p := v.proof; p.Layers = slices.Clone(p.Layers); return p }
func (v *image) Descriptor() c.ViewDescriptor {
	d := v.d
	d.Parents = slices.Clone(d.Parents)
	return d
}
