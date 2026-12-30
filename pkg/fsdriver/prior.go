package fsdriver

// PriorOptions binds explicit historical geometry to the selected method.
// Offset zero is the beginning of the authorized volume, including any
// caller-selected slice. Never substitute current block size or ownership.
type PriorOptions struct {
	Chain     ChainLimits
	BlockSize int64
	MaxRecord int64
	// MaxExpanded is supplied only to a PriorExpansion method.
	MaxExpanded   int64
	MaxCandidates int
}

// PriorLayout is an optional driver returned by MethodSelector. It requires
// one user-supplied historical block size. The selected method's identity
// and prior settings are checked before opening a source and again on resume.
type PriorLayout interface {
	Driver
	WithPriorLayout(PriorOptions) (Driver, error)
}

// PriorChains declares explicit support for bounded historical chain
// options on this method. Drivers lacking this opt-in cannot request
// delivery of any data derived from a gap hypothesis.
type PriorChains interface {
	PriorLayout
	SupportsChains() bool
}

// PriorExpansion opts into a discovery-time decompression ceiling.
// Only such prior methods receive MaxExpanded. Their saved inventory
// cannot be reused at a different ceiling, even for a report-only query.
type PriorExpansion interface {
	PriorLayout
	UsesPriorExpansion() bool
}
