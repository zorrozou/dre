package contracts

// InodeDetails is an opt-in view. Creator identifies the on-disk record
// layout, not the host on which the reader is running.
type InodeDetails struct {
	State   string      `json:"state"`
	Creator uint32      `json:"creator_os"`
	Linux   *LinuxInode `json:"linux,omitempty"`
}
type LinuxInode struct {
	Extra          uint16      `json:"extra_size"`
	UID            uint32      `json:"uid"`
	GID            uint32      `json:"gid"`
	VersionLow     uint32      `json:"version_low"`
	VersionHigh    *uint32     `json:"version_high,omitempty"`
	Project        *uint32     `json:"project_raw,omitempty"`
	AttributeBlock uint64      `json:"attribute_block"`
	WideAddress    bool        `json:"wide_address"`
	HugeEnabled    bool        `json:"huge_enabled"`
	Checksum       *uint32     `json:"checksum_raw,omitempty"`
	Usage          *InodeUsage `json:"usage,omitempty"`
	UsageState     string      `json:"usage_state"`
	ATime          InodeTime   `json:"atime"`
	CTime          InodeTime   `json:"ctime"`
	MTime          InodeTime   `json:"mtime"`
	Created        *InodeTime  `json:"created,omitempty"`
}
type InodeUsage struct {
	Count uint64 `json:"count"`
	Unit  string `json:"unit"`
	// Full-width counts can exceed the exact integer range of JSON clients.
	Bytes uint64 `json:"bytes,string"`
}
type InodeTime struct {
	Low         uint32  `json:"low"`
	Extra       *uint32 `json:"extra,omitempty"`
	Seconds     int64   `json:"seconds"`
	Nanoseconds *uint32 `json:"nanoseconds,omitempty"`
	State       string  `json:"state"`
}
