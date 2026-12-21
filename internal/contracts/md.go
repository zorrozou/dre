package contracts

// MDInventory is a metadata-only observation. A valid member does not
// establish data integrity, freshness, or the safety of a parity rebuild.
type MDInventory struct {
	Status string    `json:"status"`
	Inputs []MDInput `json:"inputs"`
	Arrays []MDArray `json:"arrays,omitempty"`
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
	Array     string   `json:"array"`
	Created   uint64   `json:"created"`
	Device    string   `json:"device,omitempty"`
	Number    int      `json:"number"`
	Slot      int      `json:"slot"`
	Role      string   `json:"role"`
	Events    uint64   `json:"events"`
	Clean     bool     `json:"clean"`
	Level     int      `json:"level"`
	Layout    uint32   `json:"layout"`
	Count     int      `json:"count"`
	Chunk     int64    `json:"chunk"`
	Component int64    `json:"component"`
	Data      Span     `json:"data"`
	Flags     uint32   `json:"flags,omitempty"`
	RoleMap   string   `json:"role_map"`
	Issues    []string `json:"issues,omitempty"`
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
