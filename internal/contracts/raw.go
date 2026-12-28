package contracts

// These literal names are reserved for explicit block-level recovery.
// They are never derived from source data or names from a recovered object.
const (
	RawDataFile  = "RAW_FRAGMENTS.bin"
	RawIndexFile = "RAW_FRAGMENTS.idx"
	RawPartFile  = "RAW_FRAGMENTS.part"
	RawMapFile   = "RAW_FRAGMENTS.map"
)

// RawSummary describes the selected logical view, not any individual member.
// The three block counts partition Blocks. Incomplete blocks never enter the
// ordinary data file. Their readable parts require separate permission.
type RawSummary struct {
	ViewID        string `json:"view_id"`
	Region        Span   `json:"region"`
	BlockSize     int64  `json:"block_size"`
	Blocks        int64  `json:"blocks"`
	Stored        int64  `json:"stored_blocks"`
	Zero          int64  `json:"zero_blocks"`
	Incomplete    int64  `json:"incomplete_blocks"`
	DataBytes     int64  `json:"data_bytes"`
	ZeroBytes     int64  `json:"zero_bytes"`
	MissingBytes  int64  `json:"missing_bytes"`
	WithheldBytes int64  `json:"withheld_bytes"`
	PartialBytes  int64  `json:"partial_bytes"`
	IndexBytes    int64  `json:"index_bytes"`
	MapBytes      int64  `json:"map_bytes"`
}

// Metadata files count toward the output budget but not the number of
// recovered files. An interrupted run can have fewer receipts than planned.
type RawReport struct {
	RawSummary
	Receipts []Receipt `json:"receipts,omitempty"`
}
