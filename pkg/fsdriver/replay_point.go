package fsdriver

// ReplaySelector binds an explicit, inclusive commit sequence to a single
// recovery method. Zero is a valid position on wrapping logs. Binding is
// pure. Open must verify the entire chain, resolve this exact commit and
// give each historical object a key scoped to the selected position.
// Never fall back to the head of the journal if the point is unavailable.
type ReplaySelector interface {
	Driver
	WithReplayPoint(sequence uint64) (Driver, error)
}
