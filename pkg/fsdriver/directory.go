package fsdriver

import (
	"context"
	c "github.com/zorrozou/dre/internal/contracts"
)

const (
	MaxDirectoryIndexBlocks = c.MaxDirectoryIndexBlocks
	MaxDirectoryIndexNodes  = c.MaxDirectoryIndexNodes
)

type (
	DirectoryIndexNode  = c.DirectoryIndexNode
	DirectoryIndexTree  = c.DirectoryIndexTree
	DirectoryIndexProof = c.DirectoryIndexProof
	DirectoryJournal    = c.DirectoryJournal
	DirectoryRelease    = c.DirectoryRelease
	DirectoryReport     = c.DirectoryReport
	DirectoryPage       = c.DirectoryPage
	DirectoryEntry      = c.DirectoryEntry
)

// DirectoryInspector is optional. An inspection is explicitly authorized
// separately from any recovery, file selection, index or preview. Reports
// are not a source of trusted links or export permissions.
type DirectoryInspector interface {
	InspectDirectories(context.Context, Volume, Probe, DirectoryOptions) (DirectoryReport, error)
}

// DirectoryHistorian is explicitly enabled by a separate plan option.
// Its result includes ordinary observations and only corroborated historical
// directory relationships. It never authorizes recovering a file.
type DirectoryHistorian interface {
	DirectoryInspector
	InspectDirectoryHistory(context.Context, Volume, Probe, DirectoryOptions) (DirectoryReport, error)
}

type DirectoryOptions struct {
	IncludeLive bool
	Limit       int // maximum pages plus entries
}
