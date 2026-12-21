package contracts

// Anchor binds a locator pattern to an approved driver and relative offset.
type Anchor struct {
	Driver string `json:"driver"`
	Offset int64  `json:"offset"`
	Bytes  []byte `json:"bytes"`
}

// LocatedVolume is evidence only. A match does not grant recovery.
type LocatedVolume struct {
	Driver DriverSpec `json:"driver"`
	Span   Span       `json:"span"`
	Probe  Probe      `json:"probe"`
	Tables []string   `json:"matching_partitions,omitempty"`
}

// Layout holds alternatives, including conflicting and incomplete tables.
// A non-nil Selected is the only partition eligible to feed file drivers.
type Layout struct {
	Status   string           `json:"status"`
	Tables   []PartitionTable `json:"tables,omitempty"`
	Selected *Partition       `json:"selected,omitempty"`
	Issues   []Finding        `json:"issues,omitempty"`
}
type PartitionTable struct {
	Scheme     string      `json:"scheme"`
	Role       string      `json:"role"`
	Sector     int64       `json:"sector_size"`
	LBA        uint64      `json:"lba"`
	DiskID     string      `json:"disk_id,omitempty"`
	TableID    string      `json:"table_id,omitempty"`
	Valid      bool        `json:"valid"`
	Reason     string      `json:"reason,omitempty"`
	Partitions []Partition `json:"partitions,omitempty"`
}
type Partition struct {
	Number     int    `json:"number"`
	Type       string `json:"type"`
	UUID       string `json:"uuid,omitempty"`
	Name       string `json:"name,omitempty"`
	Attributes uint64 `json:"attributes,omitempty"`
	Declared   Span   `json:"declared"`
	Available  *Span  `json:"available,omitempty"`
}
