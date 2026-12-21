package contracts

type AllocationKind string
type AllocationStamp struct {
	Timeline string `json:"timeline,omitempty"`
	Order    uint64 `json:"order,omitempty"`
}
type AllocationObservation struct {
	Span
	Kind      AllocationKind  `json:"kind"`
	Source    string          `json:"source"`
	Owner     string          `json:"owner,omitempty"`
	At        AllocationStamp `json:"at"`
	Confirmed bool            `json:"confirmed"`
}

type AllocationSegment struct {
	Span
	Allocation  AllocationKind `json:"allocation"`
	Unconfirmed bool           `json:"unconfirmed,omitempty"`
	Unordered   bool           `json:"unordered,omitempty"`
	References  []int          `json:"references,omitempty"`
}
type AllocationReport struct {
	Driver  DriverSpec `json:"driver"`
	Probe   Probe      `json:"probe"`
	Member  string     `json:"member"`
	Version string     `json:"version"`
	Span
	Status   string                  `json:"status"`
	History  bool                    `json:"history,omitempty"`
	Free     int64                   `json:"free_bytes"`
	Occupied int64                   `json:"occupied_bytes"`
	Unknown  int64                   `json:"unknown_bytes"`
	Conflict int64                   `json:"conflict_bytes"`
	Evidence []AllocationObservation `json:"evidence,omitempty"`
	Segments []AllocationSegment     `json:"segments"`
}
