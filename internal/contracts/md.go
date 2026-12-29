package contracts

// MDInventory is a metadata-only observation. A valid member does not
// establish data integrity, freshness, or the safety of a parity rebuild.
type MDInventory struct {
	Disks  []MemberDisk `json:"disks,omitempty"`
	Status string       `json:"status"`
	Inputs []MDInput    `json:"inputs"`
	Arrays []MDArray    `json:"arrays,omitempty"`
}

type MDInput struct {
	ID     string    `json:"id"`
	Size   int64     `json:"size"`
	Status string    `json:"status"`
	Probes []MDProbe `json:"probes,omitempty"`
}

type MDProbe struct {
	Offset  int64     `json:"offset"`
	Length  int64     `json:"length"`
	Version string    `json:"version"`
	Status  string    `json:"status"`
	Digest  string    `json:"digest,omitempty"`
	Reason  string    `json:"reason,omitempty"`
	Record  *MDRecord `json:"record,omitempty"`
}

// Geometry and all addresses are byte based. The raw event counter must
// only be compared within the same array incarnation.
type MDRecord struct {
	Array     string    `json:"array"`
	Created   uint64    `json:"created"`
	Device    string    `json:"device,omitempty"`
	Number    int       `json:"number"`
	Slot      int       `json:"slot"`
	Role      string    `json:"role"`
	Events    uint64    `json:"events"`
	Clean     bool      `json:"clean"`
	Level     int       `json:"level"`
	Layout    uint32    `json:"layout"`
	Count     int       `json:"count"`
	Chunk     int64     `json:"chunk"`
	Component int64     `json:"component"`
	Data      Span      `json:"data"`
	Flags     uint32    `json:"flags,omitempty"`
	Recovered int64     `json:"recovered_prefix,omitempty"`
	Change    *MDChange `json:"reshape,omitempty"`
	RoleMap   string    `json:"role_map"`
	Issues    []string  `json:"issues,omitempty"`
}

// MDChange records the in-progress mapping in a 1.x superblock.
// Position is a logical byte boundary. Shift is per member, in bytes.
type MDChange struct {
	Level    int    `json:"level"`
	Layout   uint32 `json:"layout"`
	Chunk    int64  `json:"chunk"`
	Delta    int    `json:"delta_disks"`
	Backward bool   `json:"backward"`
	Position int64  `json:"position"`
	Shift    int64  `json:"data_shift"`
}

// MDRegion describes one contiguous part of an in-progress reshape.
// Mapping is "previous", "new", or "uncertain".
type MDRegion struct {
	Span
	Mapping string `json:"mapping"`
}

// MDArray lists one layout hypothesis and its current best supported slots.
// Members contains IDs in slot order. An empty string denotes a missing slot.
type MDArray struct {
	Array     string   `json:"array"`
	Created   uint64   `json:"created"`
	Version   string   `json:"version"`
	Events    uint64   `json:"events"`
	Status    string   `json:"status"`
	Clean     bool     `json:"clean"`
	Level     int      `json:"level"`
	Layout    uint32   `json:"layout"`
	Chunk     int64    `json:"chunk"`
	Component int64    `json:"component"`
	Members   []string `json:"members"`
	Excluded  []string `json:"excluded,omitempty"`
	Issues    []string `json:"issues,omitempty"`
}

// MDOptions can pin the expected array and event counter. MemberBytes
// gives usable RAID0 bytes in slot order when a zone layout is incomplete.
type MDOptions struct {
	InputsSHA256 string  `json:"inputs_sha256,omitempty"`
	Array        string  `json:"array,omitempty"`
	Events       uint64  `json:"events,omitempty"`
	MemberBytes  []int64 `json:"member_bytes,omitempty"`
}
type Assembly struct {
	View      string      `json:"view"`
	Array     string      `json:"array"`
	Level     int         `json:"level"`
	Length    int64       `json:"length"`
	Inventory MDInventory `json:"inventory"`
	Regions   []MDRegion  `json:"reshape_regions,omitempty"`
	Zones     []Zone      `json:"zones,omitempty"`
}
type Zone struct {
	Span
	Start int64 `json:"member_start"`
	Slots []int `json:"slots"`
	Shift int   `json:"shift"`
}

// Contributions are parallel spans of the same length as the outer extent.
// A missing slot has no physical address or source identifier.
type Contribution struct {
	Mapping  *Mapping `json:"mapping,omitempty"`
	Slot     int      `json:"slot"`
	Role     string   `json:"role"`
	SourceID string   `json:"source_id,omitempty"`
	Physical int64    `json:"physical"`
	State    State    `json:"state"`
	Reason   string   `json:"reason,omitempty"`
}

// StripePosition uses the logical address in the array, before later
// partition, volume or file rebasing. Number starts at zero.
type StripePosition struct {
	Logical int64 `json:"logical"`
	Number  int64 `json:"number"`
	Columns int   `json:"data_columns"`
	Chunk   int64 `json:"chunk"`
}
type Derivation struct {
	Stripe *StripePosition `json:"stripe,omitempty"`
	View   string          `json:"view"`
	Method string          `json:"method"`
	Inputs []Contribution  `json:"inputs"`
}
