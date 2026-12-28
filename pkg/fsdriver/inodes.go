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
	InodeDetails     = c.InodeDetails
	LinuxInode       = c.LinuxInode
	InodeTime        = c.InodeTime
	InodeUsage       = c.InodeUsage
)

const MaxInodeRequests = c.MaxInodeRequests

// InodeDetailInspector opts into the Linux record detail contract.
// The plan must explicitly request these attributes, even for free inodes.
type InodeDetailInspector interface {
	InodeInspector
	SupportsInodeDetails() bool
}
type InodeOptions struct {
	Details     bool
	Numbers     []uint64
	IncludeLive bool
}

// InodeInspector inspects explicit record numbers or just the volume
// geometry for an empty Numbers list. It cannot authorize an export.
type InodeInspector interface {
	InspectInodes(context.Context, Volume, Probe, InodeOptions) (InodeReport, error)
}
