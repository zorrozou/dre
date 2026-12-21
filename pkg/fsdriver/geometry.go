package fsdriver

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"slices"
)

// GeometryCopy is a format-defined slot in one view at one observation
// point. Slots and byte intervals must be distinct. Disjoint ranges in
// a mapped view do not prove physically independent failure domains.
type GeometryCopy struct {
	Slot uint64
	Span
}

// GeometryCheck must validate the on-disk location, identity fields and
// applicable checksum before returning canonical bytes for comparison.
// Include the volume identity, dimensions, persistent feature bits and
// any version required by this format. Never concatenate variable-length
// fields without encoding their lengths. A rejection has a nonempty reason
// and no key. An error aborts the survey. raw is an owned copy.
type GeometryCheck func(ctx context.Context, copy GeometryCopy, raw []byte) (key []byte, reject string, err error)

type GeometryProof struct {
	Copy         GeometryCopy
	Verdict      ReplicaVerdict
	Reason       string
	PageSHA256   string
	LayoutSHA256 string
}

type GeometryResult struct {
	Proofs   []GeometryProof
	Usable   int
	Conflict bool
	// LayoutSHA256 is present only if the requested minimum was reached
	// and all locally valid keys matched, byte for byte.
	LayoutSHA256 string
}

func geometryDigest(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// CheckGeometry compares the stable fields of known metadata copies.
// It neither votes nor chooses a generation or a file tree. The driver
// is responsible for deciding which slots should exist and for checking
// mutable data, especially roots, after this comparison. Locations and
// total read size are validated before the first byte is consumed.
func CheckGeometry(ctx context.Context, v View, copies []GeometryCopy, minimum int, check GeometryCheck) (GeometryResult, error) {
	if err := ctx.Err(); err != nil {
		return GeometryResult{}, err
	}
	if v == nil || check == nil || minimum < 2 || minimum > 65536 || len(copies) == 0 {
		return GeometryResult{}, ErrRange
	}
	if len(copies) > 65536 {
		return GeometryResult{}, ErrBudget
	}
	bound := v.Descriptor().Read
	order := slices.Clone(copies)
	slices.SortFunc(order, func(a, b GeometryCopy) int { return cmp.Compare(a.Offset, b.Offset) })
	seen := make(map[uint64]bool, len(order))
	remaining := int64(128 << 20)
	for i, x := range order {
		if !x.Span.Valid() || !bound.Contains(x.Span) || seen[x.Slot] || i > 0 && x.Offset < order[i-1].End() {
			return GeometryResult{}, ErrRange
		}
		if x.Length > 1<<20 || x.Length > remaining {
			return GeometryResult{}, ErrBudget
		}
		remaining -= x.Length
		seen[x.Slot] = true
	}
	var out GeometryResult
	var reference []byte
	var projected int64
	for _, x := range order {
		if err := ctx.Err(); err != nil {
			return GeometryResult{}, err
		}
		raw, ok, e := Exact(ctx, v, x.Offset, x.Length)
		if e != nil {
			return GeometryResult{}, e
		}
		p := GeometryProof{Copy: x, Verdict: ReplicaUnavailable, Reason: "incomplete metadata copy"}
		if ok {
			p.PageSHA256 = geometryDigest(raw)
			key, why, e := check(ctx, x, raw)
			if e != nil {
				return GeometryResult{}, e
			}
			if (len(key) == 0) == (why == "") || !ValidText(why, 1024) {
				return GeometryResult{}, ErrCorrupt
			}
			if why != "" {
				p.Verdict, p.Reason = ReplicaRejected, why
			} else {
				if len(key) > 1<<20 || int64(len(key)) > 128<<20-projected {
					return GeometryResult{}, ErrBudget
				}
				projected += int64(len(key))
				p.Verdict, p.Reason = ReplicaChecked, ""
				p.LayoutSHA256 = geometryDigest(key)
				if out.Usable == 0 {
					reference = bytes.Clone(key)
				} else if !bytes.Equal(reference, key) {
					out.Conflict = true
				}
				out.Usable++
			}
		}
		out.Proofs = append(out.Proofs, p)
	}
	if err := ctx.Err(); err != nil {
		return GeometryResult{}, err
	}
	if !out.Conflict && out.Usable >= minimum {
		out.LayoutSHA256 = geometryDigest(reference)
	}
	return out, nil
}
