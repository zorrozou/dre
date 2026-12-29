package policy

import (
	"fmt"

	c "github.com/zorrozou/dre/internal/contracts"
)

// ReadRates resolves a normalized policy only against real, opened inputs.
// A member cap may narrow the default, never relax a job-wide instruction.
func ReadRates(q c.Request, single c.Origin, members []c.Origin) (map[string]int64, error) {
	if !q.Paced() {
		return nil, nil
	}
	base := q.Budget.SourceReadBPS
	if base < 0 {
		return nil, c.ErrRange
	}
	if q.Storage == nil {
		if len(q.MemberReadRates) > 0 {
			return nil, fmt.Errorf("%w: member rates require a storage graph", c.ErrGrant)
		}
		members = []c.Origin{single}
	}
	if len(members) == 0 || len(q.MemberReadRates) > len(members) {
		return nil, c.ErrGrant
	}
	rates := make(map[string]int64, len(members))
	for _, o := range members {
		if o.ID == "" {
			return nil, c.ErrGrant
		}
		rates[o.ID] = base
	}
	for i, rule := range q.MemberReadRates {
		if _, ok := rates[rule.ID]; !ok || i > 0 && q.MemberReadRates[i-1].ID >= rule.ID {
			return nil, fmt.Errorf("%w: member rate requires a unique present physical member", c.ErrGrant)
		}
		if rule.BytesPerSecond <= 0 || base > 0 && rule.BytesPerSecond > base {
			return nil, fmt.Errorf("%w: member rate must be positive and within the source limit", c.ErrRange)
		}
		rates[rule.ID] = rule.BytesPerSecond
	}
	return rates, nil
}
