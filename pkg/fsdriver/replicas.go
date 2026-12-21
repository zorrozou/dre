package fsdriver

import (
	"bytes"
	"context"
	"slices"
)

// ReplicaCheck examines a complete, private copy of one input unit. Return
// an empty reason to accept, or a bounded reason to reject just this copy.
// A non-nil error aborts the entire operation. Source is member-relative.
// A filesystem must establish version, membership and the comparison domain
// before it calls ReadReplicas.
type ReplicaCheck func(ctx context.Context, source Run, raw []byte) (reject string, err error)

type ReplicaVerdict string

const (
	ReplicaChecked     ReplicaVerdict = "checked"
	ReplicaUnchecked   ReplicaVerdict = "unchecked"
	ReplicaUnavailable ReplicaVerdict = "unavailable"
	ReplicaRejected    ReplicaVerdict = "rejected"
)

// ReplicaProof records each attempt in the order provided by the driver.
// Local validation and agreement across copies are separate tests.
type ReplicaProof struct {
	Source  Run
	Version string
	Verdict ReplicaVerdict
	Reason  string
}

// ReplicaRead owns its bytes and proofs. Source is set only if the complete
// usable copies agree. Usable counts local passes even in a conflict.
type ReplicaRead struct {
	Source   Run
	Bytes    []byte
	Proofs   []ReplicaProof
	Usable   int
	Conflict bool
}

// ReadReplicas chooses an entire logical unit from alternative mappings
// in driver priority order. No combining fragments, voting or implicit zero.
// A nil check leaves every complete copy explicitly unchecked. The caller
// still decides if that evidence is sufficient for this file or tree.
// Invalid geometry, cancellation or an I/O error never yield partial output.
func (v Volume) ReadReplicas(ctx context.Context, logical Span, copies []Run, check ReplicaCheck) (ReplicaRead, error) {
	var out ReplicaRead
	if err := ctx.Err(); err != nil {
		return out, err
	}
	proofs, err := v.planReplicas(logical, copies)
	if err != nil {
		return out, err
	}
	out.Proofs = proofs
	for i := range proofs {
		if err := ctx.Err(); err != nil {
			return ReplicaRead{}, err
		}
		proof := &proofs[i]
		r := proof.Source
		proof.Verdict = ReplicaUnavailable
		if r.State != Data {
			proof.Reason = r.Reason
			continue
		}
		m, _ := v.Member(r.Member)
		if m.View == nil {
			proof.Reason = "missing member"
			continue
		}
		data, ok, err := Exact(ctx, m.View, r.Physical, r.Length)
		if err != nil {
			return ReplicaRead{}, err
		}
		if !ok {
			proof.Reason = "incomplete unit"
			continue
		}
		proof.Verdict = ReplicaUnchecked
		if check != nil {
			why, err := check(ctx, r, slices.Clone(data))
			if err != nil {
				return ReplicaRead{}, err
			}
			if !ValidText(why, 1024) {
				return ReplicaRead{}, ErrCorrupt
			}
			if why != "" {
				proof.Verdict, proof.Reason = ReplicaRejected, why
				continue
			}
			proof.Verdict = ReplicaChecked
		}
		if out.Usable == 0 {
			out.Source, out.Bytes = r, data
		} else if !out.Conflict && !bytes.Equal(out.Bytes, data) {
			out.Conflict = true
			out.Source, out.Bytes = Run{}, nil
		}
		out.Usable++
	}
	if err := ctx.Err(); err != nil {
		return ReplicaRead{}, err
	}
	return out, nil
}

// CheckReplicas checks a recipe before any I/O. Use it when several
// replica sets have to be validated as one larger unit.
func (v Volume) CheckReplicas(logical Span, copies []Run) error {
	_, e := v.planReplicas(logical, copies)
	return e
}

func (v Volume) planReplicas(logical Span, copies []Run) ([]ReplicaProof, error) {
	if v.id == "" || !logical.Valid() || len(copies) == 0 {
		return nil, ErrRange
	}
	if len(copies) > 64 || logical.Length > 16<<20 || logical.Length > (64<<20)/int64(len(copies)) {
		return nil, ErrBudget
	}
	// Freeze the full recipe before reads or callbacks. Reject aliases on
	// one member so that repeating an address never adds a second witness.
	proofs := make([]ReplicaProof, len(copies))
	for i, r := range copies {
		if r.Span != logical || r.Unit != nil {
			return nil, ErrRange
		}
		proofs[i].Source = r
		switch r.State {
		case Data:
			m, ok := v.Member(r.Member)
			if !ok || r.Reason != "" || r.Physical < 0 || r.Physical > m.Size-r.Length {
				return nil, ErrRange
			}
			proofs[i].Version = m.Version
			for _, old := range proofs[:i] {
				p := old.Source
				if p.State == Data && p.Member == r.Member && p.Physical < r.Physical+r.Length && r.Physical < p.Physical+p.Length {
					return nil, ErrCorrupt
				}
			}
		case Missing, Unreadable:
			if r.Physical != 0 || r.Member != "" || r.Reason == "" || !ValidText(r.Reason, 1024) {
				return nil, ErrCorrupt
			}
		default:
			return nil, ErrCorrupt
		}
	}
	return proofs, nil
}
