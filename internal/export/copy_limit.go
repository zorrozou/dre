package export

import c "github.com/zorrozou/dre/internal/contracts"

// LimitPrefix preserves the full compressed-input and decoder identities.
// As for TrimCopy, only the expected logical read interval changes.
func (p *Part) LimitPrefix(n int64) error {
	if n <= 0 || !p.Source.Valid() || !p.Logical.Valid() || p.Source.Length != p.Logical.Length || n >= p.Logical.Length || p.LimitedFrom != 0 || p.Expected != "" || p.AssumedZero != 0 {
		return c.ErrGrant
	}
	origin := p.Source
	p.LimitedFrom = origin.Length
	p.Source.Length = n
	p.Logical.Length = n
	if v, ok := p.View.(checkedUnits); ok {
		p.View = v.narrow(origin, p.Source)
	}
	return nil
}
