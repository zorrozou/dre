package contracts

// PriorChainOptions requests a bounded search of historical mappings.
// Empty policy rejects all unexplained gaps. Zero values of numeric fields
// select defaults. CLI options explicitly set to zero are rejected.
type PriorChainOptions struct {
	GapPolicy   string `json:"gap_policy,omitempty"`
	MaxDepth    int    `json:"max_depth,omitempty"`
	MaxStates   int    `json:"max_states,omitempty"`
	MaxWork     int    `json:"max_work,omitempty"`
	MaxGaps     int    `json:"max_gaps,omitempty"`
	MaxGapBytes int64  `json:"max_gap_bytes,omitempty"`
}

func (q Request) ZeroHypotheses() bool {
	return q.PriorBlockSize > 0 && q.PriorChain != nil && q.PriorChain.GapPolicy == "zero-hypothesis"
}

// NormalizeChain copies the public options before filling defaults.
// In particular a resumed job cannot acquire gap authority from AllowPartial.
func (q *Request) NormalizeChain() error {
	if q.PriorChain == nil {
		return nil
	}
	a := *q.PriorChain
	if a.MaxDepth == 0 {
		a.MaxDepth = 64
	}
	if a.MaxStates == 0 {
		a.MaxStates = 65536
	}
	if a.MaxWork == 0 {
		a.MaxWork = 64 << 20
	}
	if a.MaxDepth < 1 || a.MaxDepth > 65536 || a.MaxStates < 1 || a.MaxWork < 1 || a.MaxStates > 1<<30 || a.MaxWork > 1<<30 {
		return ErrRange
	}
	switch a.GapPolicy {
	case "", "reject":
		if a.MaxGaps != 0 || a.MaxGapBytes != 0 {
			return ErrRange
		}
		a.GapPolicy = "reject"
	case "zero-hypothesis":
		if a.MaxGaps == 0 {
			a.MaxGaps = min(a.MaxStates, 1<<20)
		}
		if a.MaxGapBytes == 0 {
			a.MaxGapBytes = 4 << 30
		}
		if a.MaxGaps < 1 || a.MaxGaps > 1<<30 || a.MaxGapBytes < 1 {
			return ErrRange
		}
	default:
		return ErrRange
	}
	q.PriorChain = &a
	return nil
}
