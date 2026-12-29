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
	InodeMap         = c.InodeMap
	InodeMapHeader   = c.InodeMapHeader
	InodeSlot        = c.InodeSlot
	InodePointer     = c.InodePointer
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

// InodeMapInspector reads an extent root or traditional block pointers from an authorized record
// without dereferencing any of its entries.
type InodeMapInspector interface {
	InodeInspector
	SupportsInodeMap() bool
}

// DecodeExtentLength distinguishes the two encodings at the 32768 boundary.
func DecodeExtentLength(n uint16) (uint16, bool) { return c.DecodedLength(n) }

type InodeOptions struct {
	Map         bool
	Details     bool
	Numbers     []uint64
	IncludeLive bool
}

// InodeInspector inspects explicit record numbers or just the volume
// geometry for an empty Numbers list. It cannot authorize an export.
type InodeInspector interface {
	InspectInodes(context.Context, Volume, Probe, InodeOptions) (InodeReport, error)
}
