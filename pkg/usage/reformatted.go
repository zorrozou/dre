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
