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
	DirectoryIndexNode   = c.DirectoryIndexNode
	DirectoryIndexTree   = c.DirectoryIndexTree
	DirectoryIndexProof  = c.DirectoryIndexProof
	DirectoryJournal     = c.DirectoryJournal
	DirectoryFileRelease = c.DirectoryFileRelease
	DirectoryRelease     = c.DirectoryRelease
	DirectoryReport      = c.DirectoryReport
	DirectoryPage        = c.DirectoryPage
	DirectoryLeaf        = c.DirectoryLeaf
	DirectoryNode        = c.DirectoryNode
	DirectoryNodeLeaf    = c.DirectoryNodeLeaf
	DirectoryNodeBranch  = c.DirectoryNodeBranch
	DirectoryMapPage     = c.DirectoryMapPage
	DirectoryMapping     = c.DirectoryMapping
	DirectoryEntry       = c.DirectoryEntry
	DirectorySlot        = c.DirectorySlot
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

// DirectoryFileHistorian additionally checks the disappearance of file
// names in committed directory pages. It requires a separate plan option.
// folders includes allocated directory names only, never live files.
type DirectoryFileHistorian interface {
	DirectoryHistorian
	InspectDirectoryFileHistory(ctx context.Context, vol Volume, probe Probe, opt DirectoryOptions, folders bool) (DirectoryReport, error)
}

// DirectoryParentInspector is a narrower grant than IncludeLive.
// In addition to the deleted-only observations, it may return names of
// allocated directories in active rows only. Filter before spending the
// observation budget. IncludeLive must be false. History still requires
// explicit authorization and a DirectoryHistorian.
type DirectoryParentInspector interface {
	DirectoryInspector
	InspectDirectoryParents(ctx context.Context, vol Volume, probe Probe, opt DirectoryOptions, history bool) (DirectoryReport, error)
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
