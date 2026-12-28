package fsdriver

import (
	"context"
	c "github.com/zorrozou/dre/internal/contracts"
)

type (
	DirectoryReport = c.DirectoryReport
	DirectoryPage   = c.DirectoryPage
	DirectoryEntry  = c.DirectoryEntry
)

// DirectoryInspector is optional. An inspection is explicitly authorized
// separately from any recovery, file selection, index or preview. Reports
// are not a source of trusted links or export permissions.
type DirectoryInspector interface {
	InspectDirectories(context.Context, Volume, Probe, DirectoryOptions) (DirectoryReport, error)
}

type DirectoryOptions struct {
	IncludeLive bool
	Limit       int // maximum pages plus entries
}
