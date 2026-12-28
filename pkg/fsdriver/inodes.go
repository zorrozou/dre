package fsdriver

import (
	"context"
	c "github.com/zorrozou/dre/internal/contracts"
)

type (
	InodeReport      = c.InodeReport
	InodeGeometry    = c.InodeGeometry
	InodeObservation = c.InodeObservation
	InodeFields      = c.InodeFields
)

const MaxInodeRequests = c.MaxInodeRequests

type InodeOptions struct {
	Numbers     []uint64
	IncludeLive bool
}

// InodeInspector inspects explicit record numbers or just the volume
// geometry for an empty Numbers list. It cannot authorize an export.
type InodeInspector interface {
	InspectInodes(context.Context, Volume, Probe, InodeOptions) (InodeReport, error)
}
