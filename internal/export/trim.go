package export

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"math"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/safefs"
)

// TrimCopy checks one already authorized output part. It cannot change
// the candidate's length or merge two fragments separated by a hole.
// Return the full input digest as well, so Stage and resume can check that
// both deliveries came from the very same bytes used to decide the cut.
func TrimCopy(ctx context.Context, original Part) (Part, string, error) {
	var empty Part
	n := original.Logical.Length
	if original.AssumedZero != 0 || original.View == nil || n <= 0 || n != original.Source.Length || !original.Source.Valid() || !original.Logical.Valid() || !safefs.DeliveryName(original.Name+".trimmed") {
		return empty, "", c.ErrGrant
	}
	full, kept := sha256.New(), sha256.New()
	var decoded bool
	var zeros [32768]byte
	first, last, seen := int64(-1), int64(0), int64(0)
	e := original.View.Read(ctx, original.Source, func(p content.Piece) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if (p.State != c.Data && p.State != c.Zero && !content.Reconstructed(p.Extent) && !content.Decoded(p.Extent)) || p.Length <= 0 || p.Length > n-seen || p.Offset != original.Source.Offset+seen || int64(len(p.Bytes)) != p.Length {
			return c.ErrIdentity
		}
		decoded = decoded || p.State == c.Decoded
		b := p.Bytes
		full.Write(b)
		base := seen
		seen += p.Length
		lo, hi := 0, len(b)
		for lo < hi && b[lo] == 0 {
			lo++
		}
		if lo == hi {
			return nil
		}
		if p.State == c.Zero {
			return c.ErrIdentity
		}
		for b[hi-1] == 0 {
			hi--
		}
		start := base + int64(lo)
		if first < 0 {
			first = start
			last = start
		}
		// Defer zero runs until another nonzero byte proves they are interior.
		for pending := start - last; pending > 0; {
			if e := ctx.Err(); e != nil {
				return e
			}
			k := min(pending, int64(len(zeros)))
			kept.Write(zeros[:k])
			pending -= k
		}
		kept.Write(b[lo:hi])
		last = base + int64(hi)
		return nil
	})
	if e != nil {
		return empty, "", e
	}
	digest := hex.EncodeToString(full.Sum(nil))
	if seen != n || original.Expected != "" && digest != original.Expected {
		return empty, "", c.ErrIdentity
	}
	if first < 0 {
		return empty, digest, nil
	}
	if last <= first || last > n || original.Source.Offset > math.MaxInt64-last || original.Logical.Offset > math.MaxInt64-last {
		return empty, "", c.ErrRange
	}
	extra := original
	extra.Name += ".trimmed"
	extra.Source = c.Span{Offset: original.Source.Offset + first, Length: last - first}
	extra.Logical = c.Span{Offset: original.Logical.Offset + first, Length: last - first}
	if decoded && extra.Source != original.Source {
		// Preserve compressed-input identities and the whole decoder digest.
		// The proof at the two window boundaries must now describe the slice.
		if v, ok := original.View.(checkedUnits); ok {
			extra.View = v.narrow(original.Source, extra.Source)
		}
	}
	extra.Expected = hex.EncodeToString(kept.Sum(nil))
	return extra, digest, nil
}

func (v checkedUnits) narrow(origin, retained c.Span) checkedUnits {
	narrowed := checkedUnits{View: v.View, proofs: map[c.Span]*c.Decoding{}}
	add := func(w c.Span, d *c.Decoding) {
		start, end := max(w.Offset, retained.Offset), min(w.End(), retained.End())
		if start >= end {
			return
		}
		proof := *d
		proof.OutputOffset += start - w.Offset
		narrowed.proofs[c.Span{Offset: start, Length: end - start}] = &proof
	}
	if d := v.proofs[origin]; d != nil {
		add(origin, d)
	} else {
		for w, d := range v.proofs {
			add(w, d)
		}
	}
	return narrowed
}
