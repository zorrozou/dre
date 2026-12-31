package contracts

// DirectoryReport is an observation of namespace metadata only. Pages and
// entries cannot authorize exports or count as recovered data objects.
type DirectoryReport struct {
	Driver        DriverSpec       `json:"driver"`
	Probe         Probe            `json:"probe"`
	Volume        string           `json:"volume,omitempty"`
	Status        string           `json:"status"`
	BlockSize     int64            `json:"block_size,omitempty"`
	Uninitialized int64            `json:"uninitialized_blocks"`
	Scanned       int64            `json:"free_blocks_inspected"`
	Unreadable    int64            `json:"unreadable_blocks"`
	Unmatched     int64            `json:"unmatched_leaves"`
	Suppressed    int64            `json:"suppressed_names"`
	Issues        []Finding        `json:"issues,omitempty"`
	Pages         []DirectoryPage  `json:"pages,omitempty"`
	Entries       []DirectoryEntry `json:"entries,omitempty"`
}

// DirectoryMapPage identifies one physical mapping page consulted during
// the current directory ownership survey. The digest covers the full page.
type DirectoryMapPage struct {
	Span
	SHA256 string `json:"sha256"`
}

// DirectoryMapping is stored on the first data page only, in walk order.
type DirectoryMapping struct {
	Blocks []DirectoryMapPage `json:"blocks"`
}

// DirectoryNodeLeaf identifies one child in root hash order. Logical
// is a byte offset within the directory. The embedded physical range
// and hash identify the full observed page in the named member.
type DirectoryNodeLeaf struct {
	DirectoryMapPage
	Logical   int64  `json:"logical"`
	FirstHash uint32 `json:"first_hash"`
	LastHash  uint32 `json:"last_hash"`
	Entries   int    `json:"entries"`
	Stale     int    `json:"stale"`
}

// DirectoryNodeBranch identifies one interior page in root order. Its
// Leaves successive leaf records end at LastHash, inclusive.
type DirectoryNodeBranch struct {
	DirectoryMapPage
	Logical  int64  `json:"logical"`
	Leaves   int    `json:"leaves"`
	LastHash uint32 `json:"last_hash"`
}

// DirectoryNode is stored on data page zero only. DirectoryLeaf.Index
// identifies its root. Free and MoreFree identify consecutive tables
// in logical order. Physical positions may be non-adjacent.
type DirectoryNode struct {
	MoreFree []DirectoryMapPage    `json:"more_free,omitempty"`
	Branches []DirectoryNodeBranch `json:"branches,omitempty"`
	Leaves   []DirectoryNodeLeaf   `json:"leaves"`
	Free     DirectoryMapPage      `json:"free"`
}

// DirectoryLeaf relates one logical data page to a physical root
// index shared by the directory. Ordinal is the logical page number,
// starting at zero. Pages counts mapped pages. LogicalPages includes
// confirmed interior holes and is omitted for dense directories. IndexSHA256
// binds the observed index bytes, not their historical authenticity.
type DirectoryLeaf struct {
	LogicalPages int    `json:"logical_pages,omitempty"`
	NodeBranches int    `json:"node_branches,omitempty"`
	NodeLeaves   int    `json:"node_leaves,omitempty"`
	MappingPages int    `json:"mapping_pages,omitempty"`
	Index        Span   `json:"index"`
	IndexSHA256  string `json:"index_sha256"`
	Ordinal      int    `json:"ordinal"`
	Pages        int    `json:"pages"`
	Entries      int    `json:"entries"`
	Stale        int    `json:"stale"`
}

// Locations are member-relative bytes. A parent is the recorded dot-dot
// number, not proof that an inode or any component of its name still exists.
type DirectoryPage struct {
	Node    *DirectoryNode    `json:"node,omitempty"`
	Mapping *DirectoryMapping `json:"mapping,omitempty"`
	// InodeRecord covers the containing record when Span describes a
	// short inline region. A slot inspector may also identify the owning
	// record for each external data page. Neither authorizes data I/O.
	InodeRecord *Span             `json:"inode_record,omitempty"`
	Leaf        *DirectoryLeaf    `json:"leaf,omitempty"`
	Journal     *DirectoryJournal `json:"journal,omitempty"`
	Span
	Owner      string `json:"owner"`
	Generation string `json:"generation"`
	Parent     string `json:"parent,omitempty"`
	Kind       string `json:"kind"`
	State      string `json:"state"`
	Checksum   string `json:"checksum"`
}

// A DirectoryIndexNode is an unchanged, journaled ext4 interior page.
// Logical and Leaves are block numbers within the directory. Offsets
// locate the present and journal copies in the selected logical member.
type DirectoryIndexNode struct {
	Logical    uint32   `json:"logical"`
	HomeOffset int64    `json:"home_offset"`
	Offset     int64    `json:"offset"`
	LogBlock   uint32   `json:"log_block"`
	Sequence   uint32   `json:"sequence"`
	Leaves     []uint32 `json:"leaves"`
}

// DirectoryIndexTree supplies the complete one-level routing table.
// A flat root does not carry an interior table.
type DirectoryIndexTree struct {
	Nodes []DirectoryIndexNode `json:"nodes"`
}

const (
	MaxDirectoryIndexBlocks = 1024
	MaxDirectoryIndexNodes  = 16
)

// DirectoryIndexProof ties one old leaf to the verified active index
// and its logged root. LogicalLeaf is one-based. Offsets are relative
// to the same logical member as the journal page.
type DirectoryIndexProof struct {
	Interior    *DirectoryIndexTree `json:"interior,omitempty"`
	LogicalNode uint32              `json:"logical_node,omitempty"`
	// EmptyBefore counts verified empty transactions between the layout
	// commit and the old names. EmptyTail counts those after removal.
	// DirectoryJournal.VerifiedBetween covers the pair itself.
	EmptyBefore  uint32 `json:"empty_before,omitempty"`
	EmptyTail    uint32 `json:"empty_tail,omitempty"`
	RootPage     int    `json:"root_page"`
	RootOffset   int64  `json:"root_offset"`
	RootSequence uint32 `json:"root_sequence"`
	RootLogBlock uint32 `json:"root_log_block"`
	LeafCount    uint32 `json:"leaf_count"`
	LogicalLeaf  uint32 `json:"logical_leaf"`
}

// DirectoryJournal identifies the old parent page and its replacement.
// The page span is the source copy, HomePage references a current page,
// and AfterOffset locates the removal in the same logical member.
type DirectoryJournal struct {
	Index *DirectoryIndexProof `json:"index,omitempty"`
	// VerifiedBetween counts intervening commits checked for continuity.
	// It is zero for adjacent observations.
	VerifiedBetween uint32 `json:"verified_between,omitempty"`
	HomePage        int    `json:"home_page"`
	LogBlock        uint32 `json:"log_block"`
	Sequence        uint32 `json:"sequence"`
	ReleaseSequence uint32 `json:"release_sequence"`
	AfterOffset     int64  `json:"after_offset"`
}

// ValidInterval also bounds the amount of replay work reported for one
// relationship. Sequence numbers are unsigned and may wrap once.
func (j DirectoryJournal) ValidInterval() bool {
	return j.VerifiedBetween <= 16 && j.Sequence+1+j.VerifiedBetween == j.ReleaseSequence
}

// DirectoryRelease links an observed name to a released directory root
// and to the source offsets of its allocated and released records.
type DirectoryRelease struct {
	RootPage     int   `json:"root_page"`
	BeforeRecord int64 `json:"before_record"`
	AfterRecord  int64 `json:"after_record"`
}

// DirectoryFileRelease records the locations of the allocated and freed
// inode copies in adjacent commits and the current, identical tombstone.
// No field identifies a file-content range or grants access to one.
type DirectoryFileRelease struct {
	BeforeRecord  int64  `json:"before_record"`
	AfterRecord   int64  `json:"after_record"`
	CurrentRecord int64  `json:"current_record"`
	RecordSize    int64  `json:"record_size"`
	Generation    string `json:"generation"`
}

// NameHex preserves the on-disk component. Display is a human-readable
// hint, never a pathname. Neither endpoint proves a historical generation.
type DirectoryEntry struct {
	FileRelease *DirectoryFileRelease `json:"file_release,omitempty"`
	Slot        *DirectorySlot        `json:"slot,omitempty"`
	Release     *DirectoryRelease     `json:"release,omitempty"`
	Page        int                   `json:"page"`
	Offset      int64                 `json:"offset"`
	Object      string                `json:"object"`
	Kind        string                `json:"kind"`
	Evidence    string                `json:"evidence"`
	NameHex     string                `json:"name_hex"`
	Display     string                `json:"display,omitempty"`
	Target      string                `json:"target"`
}

// DirectorySlot records the physical bounds of a directory observation.
// TagOffset is the member-relative position identified by the slot's
// trailing tag. A slot within an unused span may retain only part of the
// object number. It cannot establish an incarnation or a content mapping.
type DirectorySlot struct {
	// UntrackedRecord is a hypothetical member-relative address, derived
	// from a number in slack. Its block was confirmed free, but no record
	// was verified or read here. Never use this field for data access.
	UntrackedRecord *Span  `json:"untracked_record,omitempty"`
	Length          int64  `json:"length"`
	ObjectBytes     int    `json:"object_bytes"`
	Unused          *Span  `json:"unused,omitempty"`
	TagOffset       *int64 `json:"tag_offset,omitempty"`
	NameHash        string `json:"name_hash,omitempty"`
}
