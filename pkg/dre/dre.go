// Package dre provides the public recovery interface. Plans are immutable
// descriptions of image and device jobs. Run, Resume and explicitly authorized ReadSamples access source content.
package dre

import (
	"context"
	c "github.com/zorrozou/dre/internal/contracts"

	"github.com/zorrozou/dre/internal/driver"
	"github.com/zorrozou/dre/internal/engine"

	"os"
)

type ReferenceScore = c.ReferenceScore

type PrefixLimit = c.PrefixLimit

type ValidationWindow = c.ValidationWindow

const DefaultCheckpointBytes = c.DefaultCheckpointBytes
const MaxCheckpointBytes = c.MaxCheckpointBytes
const MaxRules = driver.RuleLimit
const MaxScanWorkers = c.MaxScanWorkers
const MaxScanShards = c.MaxScanShards
const MaxInodeRequests = c.MaxInodeRequests

type (
	IndexRefresh          = c.IndexRefresh
	ScanProgress          = c.ScanProgress
	FileRule              = c.FileRule
	RuleLength            = c.RuleLength
	FileKey               = c.FileKey
	PriorFile             = c.PriorFile
	PriorExtent           = c.PriorExtent
	PriorAssessment       = c.PriorAssessment
	PriorSegment          = c.PriorSegment
	DirectoryIndexProof   = c.DirectoryIndexProof
	DirectoryIndexNode    = c.DirectoryIndexNode
	DirectoryIndexTree    = c.DirectoryIndexTree
	DirectoryJournal      = c.DirectoryJournal
	DirectoryFileRelease  = c.DirectoryFileRelease
	DirectoryRelease      = c.DirectoryRelease
	InodeReport           = c.InodeReport
	InodeGeometry         = c.InodeGeometry
	InodeObservation      = c.InodeObservation
	InodeFields           = c.InodeFields
	InodeMap              = c.InodeMap
	InodeMapHeader        = c.InodeMapHeader
	InodeSlot             = c.InodeSlot
	InodePointer          = c.InodePointer
	InodeDetails          = c.InodeDetails
	LinuxInode            = c.LinuxInode
	InodeTime             = c.InodeTime
	InodeUsage            = c.InodeUsage
	DirectoryReport       = c.DirectoryReport
	DirectoryEntry        = c.DirectoryEntry
	DirectorySlot         = c.DirectorySlot
	DirectoryPage         = c.DirectoryPage
	DirectoryLeaf         = c.DirectoryLeaf
	DirectoryNode         = c.DirectoryNode
	DirectoryNodeLeaf     = c.DirectoryNodeLeaf
	DirectoryNodeBranch   = c.DirectoryNodeBranch
	DirectoryMapPage      = c.DirectoryMapPage
	DirectoryMapping      = c.DirectoryMapping
	CarveSpace            = c.CarveSpace
	AllocationReport      = c.AllocationReport
	AllocationProfile     = c.AllocationProfile
	AllocationBin         = c.AllocationBin
	AllocationSegment     = c.AllocationSegment
	AllocationObservation = c.AllocationObservation
	AllocationStamp       = c.AllocationStamp
	AllocationKind        = c.AllocationKind
)

type (
	CarveFilter       = c.CarveFilter
	FreeScan          = c.FreeScan
	CarveSelection    = c.CarveSelection
	Mapping           = c.Mapping
	LVMSnapshot       = c.LVMSnapshot
	LVMThin           = c.LVMThin
	LVMOptions        = c.LVMOptions
	UBIOptions        = c.UBIOptions
	UBIAssembly       = c.UBIAssembly
	UBICopy           = c.UBICopy
	UBIDecision       = c.UBIDecision
	QCOW2Options      = c.QCOW2Options
	NANDOptions       = c.NANDOptions
	FlashGeometry     = c.FlashGeometry
	FlashMark         = c.FlashMark
	ImageLayer        = c.ImageLayer
	ImageAssembly     = c.ImageAssembly
	BackingImage      = c.BackingImage
	LVMAssembly       = c.LVMAssembly
	LVMInspectOptions = c.LVMInspectOptions
	Coverage          = c.Coverage
	MDOptions         = c.MDOptions
	Assembly          = c.Assembly
	Zone              = c.Zone
	Contribution      = c.Contribution
	Derivation        = c.Derivation
	StripePosition    = c.StripePosition
	LVMInventory      = c.LVMInventory
	LVMInput          = c.LVMInput
	LVMArea           = c.LVMArea
	LVMCopy           = c.LVMCopy
	LVMGroup          = c.LVMGroup
	LVMPhysical       = c.LVMPhysical
	LVMVolume         = c.LVMVolume
	LVMSegment        = c.LVMSegment
	LVMColumn         = c.LVMColumn
	MemberDisk        = c.MemberDisk
	MemberPartition   = c.MemberPartition
	MDInventory       = c.MDInventory
	MDInput           = c.MDInput
	MDProbe           = c.MDProbe
	MDRecord          = c.MDRecord
	MDArray           = c.MDArray
	MDChange          = c.MDChange
	MDRegion          = c.MDRegion
	Correlation       = c.Correlation
	LocatedVolume     = c.LocatedVolume
	Anchor            = c.Anchor
	ExpectedFile      = c.ExpectedFile
	Request           = c.Request
	Storage           = c.Storage
	Binding           = c.Binding
	AttachmentStatus  = c.AttachmentStatus
	LayerSpec         = c.LayerSpec
	MemberSpec        = c.MemberSpec
	CaptureDigest     = c.CaptureDigest
	CaptureMatch      = c.CaptureMatch
	MemberDigest      = c.MemberDigest
	MemberReadRate    = c.MemberReadRate
	VerifiedMember    = c.VerifiedMember
	Layout            = c.Layout
	Partition         = c.Partition
	PartitionTable    = c.PartitionTable
	Progress          = c.Progress
	ReplayWindow      = c.ReplayWindow
	ReplayCommit      = c.ReplayCommit
	Object            = c.Object
	Span              = c.Span
	Extent            = c.Extent
	Decoding          = c.Decoding
	Unit              = c.Unit
	EncodedRange      = c.EncodedRange
	State             = c.State
	PlanSpec          = c.PlanSpec
	BackupSurvey      = c.BackupSurvey
	BackupLayout      = c.BackupLayout
	BackupCopy        = c.BackupCopy
	BlockDecision     = c.BlockDecision
	BlockEvidence     = c.BlockEvidence
	BlockExample      = c.BlockExample
	Grant             = c.Grant
	Budget            = c.Budget
	PriorChainOptions = c.PriorChainOptions
	Origin            = c.Origin
	ViewDescriptor    = c.ViewDescriptor
	Finding           = c.Finding
	StreamReport      = c.StreamReport
	StreamRecord      = c.StreamRecord
	FormatHeader      = c.FormatHeader
	Candidate         = c.Candidate
	CopyLimit         = c.CopyLimit
	PayloadLimit      = c.PayloadLimit
	Receipt           = c.Receipt
	RawReport         = c.RawReport
	RawSummary        = c.RawSummary
	Preview           = c.Preview
	Summary           = c.Summary
	Report            = c.Report
)

const (
	Schema      = c.Schema
	Algorithm   = c.Algorithm
	Data        = c.Data
	Zero        = c.Zero
	Missing     = c.Missing
	Unreadable  = c.Unreadable
	Rebuilt     = c.Rebuilt
	Decoded     = c.Decoded
	Inferred    = c.Inferred
	AssumedZero = c.AssumedZero
)

var (
	ErrRange    = c.ErrRange
	ErrIdentity = c.ErrIdentity
	ErrGrant    = c.ErrGrant
	ErrUnsafe   = c.ErrUnsafe
	ErrConflict = c.ErrConflict
	ErrBusy     = c.ErrBusy
	ErrBudget   = c.ErrBudget
	ErrScanTime = c.ErrScanTime
	ErrCorrupt  = c.ErrCorrupt
)

// StorageStopCode returns storage_full, storage_quota, file_size_limit or
// the empty string. It also works before a job can save its first report.
// Keep the original error for errors.Is and inspect the workspace and
// output independently before resuming.
func StorageStopCode(err error) string { return engine.StorageStopCode(err) }

// Drivers returns the names in canonical registration order.
func Drivers() []string                { return defaultEngine().Drivers() }
func Plan(q Request) (PlanSpec, error) { return defaultEngine().Plan(q) }

// Run starts an authorized plan. A storage error opening its work directory
// can return an interrupted summary with StopPhase "workspace" and
// StopSaveFailed set. This describes only this invocation. Check for
// existing state and receipts before deciding whether to retry or resume.
func Run(ctx context.Context, p PlanSpec, g Grant) (Report, error) {
	return defaultEngine().Run(ctx, p, g)
}
func Resume(ctx context.Context, p PlanSpec, g Grant) (Report, error) {
	return defaultEngine().Resume(ctx, p, g)
}
func Query(work, id string) (Report, error) { return engine.Query(work, id) }
func Explain(work, jobID, candidateID string) (Candidate, error) {
	r, err := Query(work, jobID)
	if err != nil {
		return Candidate{}, err
	}
	for _, x := range r.Candidates {
		if x.ID == candidateID {
			return x, nil
		}
	}
	return Candidate{}, os.ErrNotExist
}
