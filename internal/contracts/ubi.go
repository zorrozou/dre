package contracts

// UBIOptions binds one exact name and offline geometry. Offset fields and
// the available capacity are checked against EC, VID and volume-table records.
type UBIOptions struct {
	EraseSize int64  `json:"erase_size"`
	MinIO     int64  `json:"min_io"`
	Volume    string `json:"volume"`
	ImageSeq  uint32 `json:"image_seq,omitempty"`
}

// UBIAssembly retains a bound on evidence size. MapsSHA256 covers all
// recorded headers, table copies and version decisions, including failures.
type UBIAssembly struct {
	View       string        `json:"view"`
	Input      string        `json:"input"`
	Volume     string        `json:"volume"`
	VolumeID   uint32        `json:"volume_id"`
	Type       string        `json:"type"`
	ImageSeq   uint32        `json:"image_seq"`
	EraseSize  int64         `json:"erase_size"`
	DataOffset int64         `json:"data_offset"`
	VIDOffset  int64         `json:"vid_offset"`
	BlockSize  int64         `json:"logical_block_size"`
	Length     int64         `json:"length"`
	Reserved   uint32        `json:"reserved_blocks"`
	GoodTables []int64       `json:"good_tables"`
	BadTables  []int64       `json:"bad_tables,omitempty"`
	BadBlocks  int64         `json:"bad_blocks,omitempty"`
	FreeBlocks int64         `json:"free_blocks,omitempty"`
	Mapped     int64         `json:"mapped"`
	Missing    int64         `json:"missing"`
	Reverted   int64         `json:"reverted"`
	Conflicts  int64         `json:"conflicts"`
	Decisions  []UBIDecision `json:"decisions,omitempty"`
	Truncated  bool          `json:"truncated,omitempty"`
	MapsSHA256 string        `json:"maps_sha256"`
}
type UBIDecision struct {
	Logical uint64    `json:"logical"`
	Result  string    `json:"result"`
	Copies  []UBICopy `json:"copies"`
}
type UBICopy struct {
	Physical int64  `json:"physical"`
	Sequence uint64 `json:"sequence"`
	Evidence string `json:"evidence"`
	Selected bool   `json:"selected,omitempty"`
}
