package fsdriver

// PriorOptions binds explicit historical geometry to the selected method.
// Offset zero is the beginning of the authorized volume, including any
// caller-selected slice. Never substitute current block size or ownership.
type PriorOptions struct {
	BlockSize     int64
	MaxRecord     int64
	MaxCandidates int
}

// PriorLayout is an optional driver returned by MethodSelector. It requires
// one user-supplied historical block size. The selected method's identity
// and prior settings are checked before opening a source and again on resume.
type PriorLayout interface {
	Driver
	WithPriorLayout(PriorOptions) (Driver, error)
}
