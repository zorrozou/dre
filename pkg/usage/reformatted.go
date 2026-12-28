package usage

import f "github.com/zorrozou/dre/pkg/fsdriver"

// Reformatted is an optional recovery method on an earlier filesystem.
// Bind the explicitly selected prior identity and the driver for the
// current filesystem before accessing bytes. The engine pins both driver
// versions. The current driver provides allocation evidence only.
type Reformatted interface {
	f.Driver
	WithCurrentVolume(priorID string, current Historian) (f.Driver, error)
}

// WholeUnitHistory optionally offers a conservative historian for previous
// mappings. A retained file shorter than a cluster may still have claimed
// that entire cluster. Observed logical bytes in normal history queries
// stay unchanged. The provider must keep the same identity and scope.
type WholeUnitHistory interface {
	Historian
	WholeUnitHistory() Historian
}
