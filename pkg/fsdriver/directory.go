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
	DirectoryLeaf       = c.DirectoryLeaf
	DirectoryNode       = c.DirectoryNode
	DirectoryNodeLeaf   = c.DirectoryNodeLeaf
	DirectoryNodeBranch = c.DirectoryNodeBranch
	DirectoryMapPage    = c.DirectoryMapPage
	DirectoryMapping    = c.DirectoryMapping
	DirectoryEntry      = c.DirectoryEntry
	DirectorySlot       = c.DirectorySlot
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

// DirectoryInspectionMethod explicitly opts a selected method into
// record and slot diagnostics. Embedding a general Driver must not
// silently enable an unrelated directory inspector.
type DirectoryInspectionMethod interface {
	DirectoryInspector() DirectoryInspector
}

// UntrackedDirectoryMethod is an explicit diagnostic-only selection.
// A name whose former record address is now in free space may be
// retained as untracked. It cannot supply a verified path or a file.
type UntrackedDirectoryMethod interface {
	DirectoryInspectionMethod
	UntrackedDirectoryNames() bool
}

func ForDirectoryInspection(d Driver, selected bool) (DirectoryInspector, bool) {
	if selected {
		m, ok := d.(DirectoryInspectionMethod)
		if !ok {
			return nil, false
		}
		p := m.DirectoryInspector()
		return p, p != nil
	}
	p, ok := d.(DirectoryInspector)
	return p, ok
}
