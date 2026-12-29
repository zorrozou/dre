package contracts

// Inode inspections are separately granted metadata observations.
// Record and bitmap spans are relative to the selected data member.
const MaxInodeRequests = 128

func (q Request) InodeInspection() bool { return q.InspectGeometry || len(q.InspectInodes) > 0 }

type InodeReport struct {
	Driver       DriverSpec         `json:"driver"`
	Probe        Probe              `json:"probe"`
	Status       string             `json:"status"`
	Geometry     *InodeGeometry     `json:"geometry,omitempty"`
	Observations []InodeObservation `json:"observations,omitempty"`
}

type InodeGeometry struct {
	ClassicPointers bool    `json:"classic_pointers,omitempty"`
	CreatorOS       *uint32 `json:"creator_os,omitempty"`
	Superblock      Span    `json:"superblock"`
	SuperCheck      string  `json:"superblock_check"`
	Blocks          int64   `json:"blocks"`
	BlockSize       int64   `json:"block_size"`
	Inodes          int64   `json:"inodes"`
	InodeSize       int64   `json:"inode_size"`
	FirstOrdinary   int64   `json:"first_ordinary"`
	Groups          int64   `json:"groups"`
	BlocksPerGroup  int64   `json:"blocks_per_group"`
	InodesPerGroup  int64   `json:"inodes_per_group"`
	DescriptorSize  int64   `json:"descriptor_size"`
	TableCheck      string  `json:"table_layout"`
}

type InodeObservation struct {
	Number          uint64       `json:"number"`
	State           string       `json:"state"`
	Group           *int64       `json:"group,omitempty"`
	Descriptor      *Span        `json:"descriptor,omitempty"`
	DescriptorCheck string       `json:"descriptor_check,omitempty"`
	BitmapByte      *Span        `json:"bitmap_byte,omitempty"`
	BitmapCheck     string       `json:"bitmap_check,omitempty"`
	Bit             *uint8       `json:"bit,omitempty"`
	Allocation      string       `json:"allocation,omitempty"`
	Record          *Span        `json:"record,omitempty"`
	RecordCheck     string       `json:"record_check,omitempty"`
	Fields          *InodeFields `json:"fields,omitempty"`
}

// Preserve the low time and block words, without assuming an epoch,
// host time zone, interpretation of i_dtime or block-count unit.
type InodeFields struct {
	Map        *InodeMap     `json:"map,omitempty"`
	Details    *InodeDetails `json:"details,omitempty"`
	Kind       string        `json:"kind"`
	Mode       uint16        `json:"mode"`
	Size       int64         `json:"size"`
	Links      uint16        `json:"links"`
	Generation uint32        `json:"generation"`
	Flags      uint32        `json:"flags"`
	BlocksLow  uint32        `json:"blocks_lo"`
	ATimeLow   uint32        `json:"atime_lo"`
	CTimeLow   uint32        `json:"ctime_lo"`
	MTimeLow   uint32        `json:"mtime_lo"`
	DTimeRaw   uint32        `json:"dtime_raw"`
}
