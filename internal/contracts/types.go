// Package contracts is the dependency-free schema shared by the engine and its adapters.
package contracts

import (
	"errors"
	"fmt"
	"math"
)

const Schema = 2
const MaxScanWorkers = 16
const MaxScanShards = 8
const BatchIndexVersion = "+batch-index/1"
const RefreshVersion = "+refresh-index/1"
const StreamRefreshVersion = "+stream-refresh/1"

// A fused refresh retains one logical region plus the signature lookahead.
// Other scans and ordinary refreshes do not use this window.
const MaxStreamRegion = 64 << 20
const MaxIndexedRegions = 1 << 15
const Algorithm = "recovery/5"

var (
	ErrRange    = errors.New("outside authorized extent")
	ErrIdentity = errors.New("source or plan changed")
	ErrGrant    = errors.New("grant does not match plan")
	ErrUnsafe   = errors.New("unsafe path or object")
	ErrConflict = errors.New("existing output conflicts with recorded intent")
	ErrBusy     = errors.New("job is locked")
	ErrBudget   = errors.New("budget exhausted")
	ErrScanTime = fmt.Errorf("%w: scan time exhausted", ErrBudget)
	ErrCorrupt  = errors.New("invalid job record")
)

// Span is a nonempty half-open range. Call Valid before using End for untrusted input.
type Span struct {
	Offset int64 `json:"offset"`
	Length int64 `json:"length"`
}

func (s Span) Valid() bool {
	return s.Offset >= 0 && s.Length > 0 && s.Offset <= math.MaxInt64-s.Length
}
func (s Span) End() int64 { return s.Offset + s.Length }
func (s Span) Contains(x Span) bool {
	return s.Valid() && x.Valid() && s.Offset <= x.Offset && x.End() <= s.End()
}
func (s Span) String() string { return fmt.Sprintf("[%d,%d)", s.Offset, s.End()) }

type State string

const (
	Data        State = "data"
	Zero        State = "known_zero"
	Missing     State = "missing"
	Unreadable  State = "unreadable"
	Rebuilt     State = "rebuilt"
	Decoded     State = "decoded"
	Inferred    State = "inferred"
	AssumedZero State = "inferred_zero"
)

type Extent struct {
	Decoding   *Decoding   `json:"decoding,omitempty"`
	Mapping    *Mapping    `json:"mapping,omitempty"`
	Derivation *Derivation `json:"derivation,omitempty"`
	Span
	State    State  `json:"state"`
	SourceID string `json:"source_id,omitempty"`
	Physical int64  `json:"physical"`
	Reason   string `json:"reason,omitempty"`
}

// BlockIdentity is zero for ordinary images. Addresses are bytes, even on
// disks reporting a logical sector larger than the sysfs accounting unit.
type BlockIdentity struct {
	Number   string `json:"number"`
	Disk     string `json:"disk"`
	Sequence uint64 `json:"sequence"`
	Start    int64  `json:"start"`
	Capacity int64  `json:"capacity"`
	Logical  int64  `json:"logical"`
	Physical int64  `json:"physical"`
	ReadOnly bool   `json:"read_only"`
	Session  string `json:"session"`
}

type Origin struct {
	Block      BlockIdentity `json:"block,omitzero"`
	ID         string        `json:"id"`
	Role       string        `json:"role"`
	Path       string        `json:"path"`
	Size       int64         `json:"size"`
	ModifiedNS int64         `json:"modified_ns"`
	Object     string        `json:"object"`
}
type ViewDescriptor struct {
	ID      string   `json:"id"`
	Version string   `json:"version"`
	Kind    string   `json:"kind"`
	Parents []string `json:"parents,omitempty"`
	Read    Span     `json:"read"`
}
type Budget struct {
	// SourceReadBPS caps requested physical bytes per second independently
	// on each present input. ReadBytes remains the cumulative job budget.
	SourceReadBPS   int64 `json:"source_read_bps,omitempty"`
	PayloadBytes    int64 `json:"payload_bytes,omitempty"`
	CheckpointBytes int   `json:"checkpoint_bytes,omitempty"`
	ScanSeconds     int64 `json:"scan_seconds,omitempty"`
	ReadBytes       int64 `json:"read_bytes,omitempty"`
	WriteBytes      int64 `json:"write_bytes,omitempty"`
	Candidates      int   `json:"candidates,omitempty"`
}
type Request struct {
	// IncludeLiveDirectories permits active directory rows in addition to deletion hints.
	IncludeLiveDirectories bool `json:"include_live_directories,omitempty"`

	VerifyCapture        bool               `json:"verify_capture,omitempty"`
	InodeMap             bool               `json:"inode_map,omitempty"`
	InodeDetails         bool               `json:"inode_details,omitempty"`
	InspectGeometry      bool               `json:"inspect_geometry,omitempty"`
	InspectInodes        []uint64           `json:"inspect_inodes,omitempty"`
	PortableNames        bool               `json:"portable_names,omitempty"`
	JoinFragments        bool               `json:"join_fragments,omitempty"`
	PreviewBudget        int64              `json:"preview_budget,omitempty"`
	Jobs                 int                `json:"jobs,omitempty"`
	CopyToLimit          bool               `json:"copy_to_limit,omitempty"`
	ScanAllocated        bool               `json:"scan_allocated,omitempty"`
	NoDedup              bool               `json:"no_dedup,omitempty"`
	Trim                 bool               `json:"trim,omitempty"`
	ScanWorkers          int                `json:"scan_workers,omitempty"`
	ScanShards           int                `json:"scan_shards,omitempty"`
	ScanWithHash         bool               `json:"scan_with_hash,omitempty"`
	CarveFilter          *CarveFilter       `json:"carve_filter,omitempty"`
	Rules                []FileRule         `json:"rules,omitempty"`
	StreamRules          []FileRule         `json:"stream_rules,omitempty"`
	InspectDirectories   bool               `json:"inspect_directories,omitempty"`
	DirectoryFileHistory bool               `json:"directory_file_history,omitempty"`
	DirectoryHistory     bool               `json:"directory_history,omitempty"`
	RawBlockSize         int64              `json:"raw_block_size,omitempty"`
	ExpectedFile         *ExpectedFile      `json:"expected_file,omitempty"`
	PriorVolume          string             `json:"prior_volume,omitempty"`
	CurrentDriver        string             `json:"current_driver,omitempty"`
	ProbeBackups         bool               `json:"probe_backups,omitempty"`
	ProbeBlockFormats    []string           `json:"probe_block_formats,omitempty"`
	ProbeBlockSizes      []int64            `json:"probe_block_sizes,omitempty"`
	PriorChain           *PriorChainOptions `json:"prior_chain,omitempty"`
	PriorBlockSize       int64              `json:"prior_block_size,omitempty"`
	HintBlockSize        int64              `json:"hint_block_size,omitempty"`
	TextBlockSize        int64              `json:"text_block_size,omitempty"`
	TextMinScore         int                `json:"text_min_score,omitempty"`
	StreamFormats        []string           `json:"stream_formats,omitempty"`
	MemberReadRates      []MemberReadRate   `json:"member_read_rates,omitempty"`
	MemberSHA256         []MemberDigest     `json:"member_sha256,omitempty"`
	MatchSHA256          []string           `json:"match_sha256,omitempty"`
	SaveIndex            bool               `json:"save_index,omitempty"`
	TrackBatches         bool               `json:"track_batches,omitempty"`
	RefreshIndex         string             `json:"refresh_index,omitempty"`
	FromIndex            string             `json:"from_index,omitempty"`
	ReportOnly           bool               `json:"report_only,omitempty"`
	ListOnly             bool               `json:"list_only,omitempty"`
	ObjectIDs            []string           `json:"object_ids,omitempty"`
	CandidateIDs         []string           `json:"candidate_ids,omitempty"`
	PriorFile            *PriorFile         `json:"prior_file,omitempty"`
	InspectAllocation    Span               `json:"inspect_allocation,omitzero"`
	AllocationMember     string             `json:"allocation_member,omitempty"`
	AllocationBins       int                `json:"allocation_bins,omitempty"`
	AllocationHistory    bool               `json:"allocation_history,omitempty"`
	InspectLVM           bool               `json:"inspect_lvm,omitempty"`
	LVMBackup            string             `json:"lvm_backup,omitempty"`
	LVMHistory           bool               `json:"lvm_history,omitempty"`
	MemberPartitions     bool               `json:"member_partitions,omitempty"`
	InspectMD            bool               `json:"inspect_md,omitempty"`
	Storage              *Storage           `json:"storage,omitempty"`
	ScanConfirmedFree    bool               `json:"scan_confirmed_free,omitempty"`
	FreeCarvesOnly       bool               `json:"free_carves_only,omitempty"`
	OuterOnly            bool               `json:"outer_only,omitempty"`
	FindVolumes          bool               `json:"find_volumes,omitempty"`
	LayoutOnly           bool               `json:"layout_only,omitempty"`
	Partition            int                `json:"partition,omitempty"`
	SectorSize           int64              `json:"sector_size,omitempty"`
	IncludeLive          bool               `json:"include_live,omitempty"`
	ReplayAt             string             `json:"replay_at,omitempty"`
	Methods              []string           `json:"methods,omitempty"`
	Drivers              []string           `json:"drivers"`
	MaxExpanded          int64              `json:"max_expanded"`
	Source               string             `json:"source"`
	Device               bool               `json:"device,omitempty"`
	Work                 string             `json:"work"`
	Output               string             `json:"output"`
	Directory            string             `json:"directory,omitempty"`
	Read                 Span               `json:"read"`
	Gaps                 []Span             `json:"gaps,omitempty"`
	Window               int                `json:"window"`
	MaxRecord            int64              `json:"max_record"`
	AllowPartial         bool               `json:"allow_partial"`
	Budget               Budget             `json:"budget"`
}
type PlanSpec struct {
	BatchRules        string           `json:"batch_rules,omitempty"`
	CurrentFilesystem *DriverSpec      `json:"current_filesystem,omitempty"`
	Anchors           []Anchor         `json:"anchors,omitempty"`
	Filesystems       []DriverSpec     `json:"filesystems,omitempty"`
	ID                string           `json:"id"`
	Schema            int              `json:"schema"`
	Algorithm         string           `json:"algorithm"`
	Request           Request          `json:"request"`
	Origin            Origin           `json:"origin,omitzero"`
	Origins           []Origin         `json:"origins,omitempty"`
	Views             []ViewDescriptor `json:"views,omitempty"`
	View              ViewDescriptor   `json:"view"`
	Placement         string           `json:"placement,omitempty"`
	WorkObject        string           `json:"work_object"`
	OutputObject      string           `json:"output_object"`
}

// A normalized request lists the carving rules first, followed by
// the filesystem drivers in Filesystems. A combined job saves marker
// positions and discovers filesystem objects anew on every reuse.
func (p PlanSpec) HasCarvers() bool {
	return len(p.Request.Drivers) > len(p.Filesystems)
}

const MixedIndexVersion = "+mixedindex/1"

type Grant struct {
	PlanID string `json:"plan_id"`
}
type Finding struct {
	Check  string `json:"check"`
	Result string `json:"result"`
	Reason string `json:"reason"`
}

// Correlation records an exact byte correspondence. It gives no authority
// over the other object's identity, version, ownership or directory.
type Correlation struct {
	Result     string `json:"result"`
	OtherID    string `json:"other_id"`
	Format     string `json:"format"`
	Check      string `json:"check"`
	DeliverVia string `json:"deliver_via,omitempty"`
}

// FormatHeader is evidence from a recognized format envelope. Version
// belongs to the on-disk codec, not to an object or a snapshot. A hint
// does not establish a path, a complete record or application readability.
type FormatHeader struct {
	Version        int32  `json:"version"`
	NameHex        string `json:"name_hex"`
	Classification string `json:"classification"`
	ExtensionHint  string `json:"extension_hint"`
}

// CarveSpace is a delivery restriction, not a claim about past ownership.
// Blocker is the first conflicting span in the candidate's view.
type CarveSpace struct {
	Driver  DriverSpec `json:"driver"`
	State   string     `json:"state"`
	Blocker Span       `json:"blocker,omitzero"`
}

type Candidate struct {
	// NTFSMappingBeforeSelection records only a warning on a deleted NTFS
	// object when the request can remove other claims from the saved report.
	NTFSMappingBeforeSelection string          `json:"ntfs_mapping_before_selection,omitempty"`
	PrefixLimit                *PrefixLimit    `json:"prefix_limit,omitempty"`
	ReferenceScore             *ReferenceScore `json:"reference_score,omitempty"`
	CarveSpace                 *CarveSpace     `json:"carve_space,omitempty"`
	AssumedZero                int64           `json:"inferred_zero_bytes,omitempty"`
	HypothesisSHA256           string          `json:"hypothesis_sha256,omitempty"`
	Stream                     *StreamReport   `json:"stream_check,omitempty"`
	Header                     FormatHeader    `json:"format_header,omitzero"`
	CheckedSHA256              string          `json:"checked_sha256,omitempty"`
	StorageVersion             string          `json:"storage_version,omitempty"`
	ContainedBy                string          `json:"contained_by,omitempty"`
	SelectionExcluded          bool            `json:"selection_excluded,omitempty"`
	NestedReportOnly           bool            `json:"nested_report_only,omitempty"`
	Correlation                *Correlation    `json:"correlation,omitempty"`
	File                       *Object         `json:"file,omitempty"`
	Driver                     string          `json:"driver"`
	ID                         string          `json:"id"`
	ViewID                     string          `json:"view_id"`
	Region                     Span            `json:"region"`
	Codec                      string          `json:"codec"`
	Content                    []Extent        `json:"content"`
	Readable                   int64           `json:"readable"`
	Evidence                   []Finding       `json:"evidence"`
	Grade                      string          `json:"grade"`
	Provenance                 string          `json:"provenance"`
	Version                    string          `json:"version"`
	Disposition                string          `json:"disposition"`
}

// CarvedWhole means the entire proposed interval was readable and the
// boundary rule passed. Only verified carries a matching format checksum.
func (x Candidate) CarvedWhole() bool {
	return x.PrefixLimit == nil && x.File == nil && (x.Grade == "verified" || x.Grade == "structured") && x.Region.Valid() && x.Readable == x.Region.Length
}

type Receipt struct {
	LimitedFrom int64  `json:"limited_from,omitempty"`
	AssumedZero int64  `json:"inferred_zero_bytes,omitempty"`
	CandidateID string `json:"candidate_id"`
	File        string `json:"file"`
	Logical     Span   `json:"logical"`
	SHA256      string `json:"sha256"`
	Verified    bool   `json:"verified"` // Output read-back only. A reference digest is a separate candidate check.
}

// Preview counts potential output units under the current filters. These
// estimates are never verification receipts or permission to write.
type Preview struct {
	TrimFiles   int   `json:"trim_files,omitempty"`
	TrimWritten int64 `json:"trim_written,omitempty"`
	Candidates  int   `json:"candidates"`
	Files       int   `json:"files"`
	Fragments   int   `json:"fragments"`
	Hypotheses  int   `json:"hypotheses,omitempty"`
	AssumedZero int64 `json:"inferred_zero_bytes,omitempty"`
	Written     int64 `json:"bytes"`
	RawFiles    int   `json:"raw_files,omitempty"`
	RawWritten  int64 `json:"raw_bytes,omitempty"`
}

// ScanProgress describes the last committed boundary, not an estimate of
// the total job duration. NextOffset is relative to the job's logical view.
type ScanProgress struct {
	Seconds    int64  `json:"seconds"`
	Phase      string `json:"phase"`
	NextOffset int64  `json:"next_offset"`
	Headers    int    `json:"headers"`
	Checked    int    `json:"checked"`
	TimedOut   bool   `json:"timed_out"`
}

// IndexRefresh counts logical discovery coverage. Every byte of the
// current view was fingerprinted, and all validation runs again.
type IndexRefresh struct {
	SourceIndex      string `json:"source_index"`
	ReusedRegions    int    `json:"reused_regions"`
	RescannedRegions int    `json:"rescanned_regions"`
	ReusedBytes      int64  `json:"reused_bytes"`
	RescannedBytes   int64  `json:"rescanned_bytes"`
}

type Summary struct {
	FreeScan     *FreeScan     `json:"free_scan,omitempty"`
	IndexRefresh *IndexRefresh `json:"index_refresh,omitempty"`
	// StopSaveFailed is only returned to a live caller when recording the stop failed.
	StopSaveFailed    bool            `json:"stop_save_failed,omitempty"`
	StopPhase         string          `json:"stop_phase,omitempty"`
	StopCode          string          `json:"stop_code,omitempty"`
	PreviewUsage      *PreviewUsage   `json:"preview_usage,omitempty"`
	ExportWorkers     int             `json:"export_workers,omitempty"`
	CopyLimit         *CopyLimit      `json:"copy_limit,omitempty"`
	TrimFiles         int             `json:"trim_files,omitempty"`
	TrimWritten       int64           `json:"trim_written,omitempty"`
	ScanProgress      *ScanProgress   `json:"scan_progress,omitempty"`
	CarveSelection    *CarveSelection `json:"carve_selection,omitempty"`
	ReportOnly        bool            `json:"report_only,omitempty"`
	Preview           *Preview        `json:"preview,omitempty"`
	RawWritten        int64           `json:"raw_written,omitempty"`
	RawFiles          int             `json:"raw_files,omitempty"`
	BackupSurvey      *BackupSurvey   `json:"backup_survey,omitempty"`
	BlockProbe        *BlockDecision  `json:"block_probe,omitempty"`
	Hypotheses        int             `json:"hypotheses_delivered,omitempty"`
	AssumedZero       int64           `json:"inferred_zero_bytes,omitempty"`
	StreamsChecked    int             `json:"streams_checked,omitempty"`
	StreamRecords     int             `json:"stream_records,omitempty"`
	DigestChecks      int             `json:"digest_checks,omitempty"`
	DigestMatches     int             `json:"digest_matches,omitempty"`
	UnmatchedSHA256   []string        `json:"unmatched_sha256,omitempty"`
	IndexID           string          `json:"index_id,omitempty"`
	IndexRegions      int             `json:"index_regions,omitempty"`
	IndexRegionBytes  int64           `json:"index_region_bytes,omitempty"`
	ReusedIndex       string          `json:"reused_index,omitempty"`
	ListOnly          bool            `json:"list_only,omitempty"`
	AmbiguousObjects  []string        `json:"ambiguous_objects,omitempty"`
	SelectionExcluded int             `json:"selection_excluded,omitempty"`
	Unmatched         []string        `json:"unmatched,omitempty"`
	LVMVersions       int             `json:"lvm_versions,omitempty"`
	MDArrays          int             `json:"md_arrays,omitempty"`
	Outer             int             `json:"outer_verified_ranges,omitempty"`
	Nested            int             `json:"nested_verified_ranges,omitempty"`
	OuterStructured   int             `json:"outer_structured_ranges,omitempty"`
	NestedStructured  int             `json:"nested_structured_ranges,omitempty"`
	SuppressedNested  int             `json:"nested_report_only,omitempty"`
	SuppressedBytes   int64           `json:"nested_bytes_not_written,omitempty"`
	Conflicts         int             `json:"format_conflicts,omitempty"`
	Correlated        int             `json:"correlated_pairs,omitempty"`
	Coalesced         int             `json:"coalesced_deliveries,omitempty"`
	AvoidedBytes      int64           `json:"avoided_duplicate_bytes,omitempty"`
	Volumes           int             `json:"volumes,omitempty"`
	JobID             string          `json:"job_id"`
	Status            string          `json:"status"`
	Scanned           int64           `json:"scanned"`
	Unscanned         int64           `json:"unscanned"`
	Gaps              []Span          `json:"gaps,omitempty"`
	ReadBytes         int64           `json:"read_bytes"`
	Candidates        int             `json:"candidates"`
	Delivered         int             `json:"delivered"`
	Written           int64           `json:"written"`
	Withheld          int             `json:"withheld"`

	// ReusedDiscoveryBytes reports logical coverage including holes.
	// ReadBytes measures actual source I/O charged to this job.
	ReusedDiscoveryBytes int64 `json:"reused_discovery_bytes,omitempty"`
	ReusedMarkers        int   `json:"reused_markers,omitempty"`
}
type Report struct {
	CaptureMatches  []CaptureMatch     `json:"capture_matches,omitempty"`
	Inodes          *InodeReport       `json:"inode_inspection,omitempty"`
	Trimmed         []Receipt          `json:"trimmed,omitempty"`
	Directories     *DirectoryReport   `json:"directories,omitempty"`
	RawFragments    *RawReport         `json:"raw_fragments,omitempty"`
	BackupLayouts   []BackupLayout     `json:"backup_layouts,omitempty"`
	BlockSizes      []BlockEvidence    `json:"block_sizes,omitempty"`
	VerifiedMembers []VerifiedMember   `json:"verified_members,omitempty"`
	Allocation      *AllocationReport  `json:"allocation,omitempty"`
	Coverage        *Coverage          `json:"coverage,omitempty"`
	UBI             []UBIAssembly      `json:"ubi,omitempty"`
	Images          []ImageAssembly    `json:"images,omitempty"`
	LVMAssemblies   []LVMAssembly      `json:"lvm_assemblies,omitempty"`
	Assemblies      []Assembly         `json:"assemblies,omitempty"`
	LVM             *LVMInventory      `json:"lvm,omitempty"`
	MD              *MDInventory       `json:"md,omitempty"`
	Attachments     []AttachmentStatus `json:"attachments,omitempty"`
	Volumes         []LocatedVolume    `json:"volumes,omitempty"`
	Layout          *Layout            `json:"layout,omitempty"`
	Filesystems     []Progress         `json:"filesystems,omitempty"`
	Summary         Summary            `json:"summary"`
	Candidates      []Candidate        `json:"candidates"`
	Receipts        []Receipt          `json:"receipts"`
}

const FreeScanVersion = "+free-scan/1"
const MappedScanVersion = "+mapped-scan/1"

// FreeScan describes marker discovery, not file delivery. Scanned in
// Summary still tracks the logical cursor over the complete view.
// Eligible and Skipped partition that prefix, including known read gaps.
// Read counters describe the initial identity check, initial map pass
// and successful search batches. Summary.ReadBytes includes retries,
// validation and subsequent independent allocation and history checks.
type FreeScan struct {
	Span
	EvidenceSHA256 string `json:"evidence_sha256"`
	Observations   int    `json:"observations"`
	Runs           int    `json:"free_runs"`
	Free           int64  `json:"free_bytes"`
	Occupied       int64  `json:"occupied_bytes"`
	Unknown        int64  `json:"unknown_bytes"`
	Eligible       int64  `json:"eligible_bytes"`
	Skipped        int64  `json:"skipped_bytes"`
	InitialRead    int64  `json:"initial_read_bytes"`
	MapRead        int64  `json:"map_read_bytes"`
	SearchRead     int64  `json:"search_read_bytes"`
}
