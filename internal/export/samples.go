package export

import (
	"context"
	"crypto/sha256"
	"encoding/hex"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

// ReadSample reads an interval of one authorized delivery, never the
// address supplied by a caller as a physical offset. Full-file checks
// remain full-file checks. A clipped decode still validates its unit.
func (p Part) ReadSample(ctx context.Context, w c.Span) (c.Sample, error) {
	var none c.Sample
	if !p.Logical.Contains(w) || w.Length > c.MaxSampleBytes || !p.Source.Valid() || p.Source.Length != p.Logical.Length || p.AssumedZero != 0 || p.View == nil {
		return none, c.ErrGrant
	}
	if e := ctx.Err(); e != nil {
		return none, e
	}
	region := c.Span{Offset: p.Source.Offset + (w.Offset - p.Logical.Offset), Length: w.Length}
	if !p.Source.Contains(region) {
		return none, c.ErrRange
	}
	read := region
	v := p.View
	if p.Expected != "" {
		read = p.Source
	} else if u, ok := v.(checkedUnits); ok {
		v = u.narrow(p.Source, region)
	}
	a := c.Sample{SampleRange: c.SampleRange{CandidateID: p.ID, Logical: w}, Part: p.Logical, LimitedFrom: p.LimitedFrom, Bytes: make([]byte, 0, int(w.Length))}
	cursor := read.Offset
	h := sha256.New()
	e := v.Read(ctx, read, func(b content.Piece) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		if b.Offset != cursor || !read.Contains(b.Span) || b.Length != int64(len(b.Bytes)) {
			return c.ErrIdentity
		}
		cursor = b.End()
		l, r := max(b.Offset, region.Offset), min(b.End(), region.End())
		n := max(int64(0), r-l)
		switch {
		case b.State == c.Data:
			a.Direct += n
		case b.State == c.Zero:
			for _, v := range b.Bytes {
				if v != 0 {
					return c.ErrIdentity
				}
			}
			a.KnownZero += n
		case content.Reconstructed(b.Extent):
			a.Rebuilt += n
		case content.Decoded(b.Extent):
			a.Decoded += n
		default:
			return c.ErrIdentity
		}
		if p.Expected != "" {
			h.Write(b.Bytes)
		}
		if n > 0 {
			a.Bytes = append(a.Bytes, b.Bytes[l-b.Offset:r-b.Offset]...)
		}
		return nil
	})
	if e != nil {
		return none, e
	}
	if e = ctx.Err(); e != nil {
		return none, e
	}
	if cursor != read.End() || int64(len(a.Bytes)) != w.Length || a.Direct+a.KnownZero+a.Decoded+a.Rebuilt != w.Length || p.Expected != "" && hex.EncodeToString(h.Sum(nil)) != p.Expected {
		return none, c.ErrIdentity
	}
	sum := sha256.Sum256(a.Bytes)
	a.SHA256 = hex.EncodeToString(sum[:])
	return a, nil
}
