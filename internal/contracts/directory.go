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

// Locations are member-relative bytes. A parent is the recorded dot-dot
// number, not proof that an inode or any component of its name still exists.
type DirectoryPage struct {
	Span
	Owner      string `json:"owner"`
	Generation string `json:"generation"`
	Parent     string `json:"parent,omitempty"`
	Kind       string `json:"kind"`
	State      string `json:"state"`
	Checksum   string `json:"checksum"`
}

// NameHex preserves the on-disk component. Display is a human-readable
// hint, never a pathname. Neither endpoint proves a historical generation.
type DirectoryEntry struct {
	Page     int    `json:"page"`
	Offset   int64  `json:"offset"`
	Object   string `json:"object"`
	Kind     string `json:"kind"`
	Evidence string `json:"evidence"`
	NameHex  string `json:"name_hex"`
	Display  string `json:"display,omitempty"`
	Target   string `json:"target"`
}
