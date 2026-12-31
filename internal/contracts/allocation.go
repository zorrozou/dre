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

// AllocationBin counts bytes in one bounded member-relative interval.
// Reserved and Shared are already included in Occupied.
type AllocationBin struct {
	Span
	Free     int64 `json:"free_bytes"`
	Occupied int64 `json:"occupied_bytes"`
	Reserved int64 `json:"reserved_bytes"`
	Shared   int64 `json:"shared_bytes"`
	Unknown  int64 `json:"unknown_bytes"`
	Conflict int64 `json:"conflict_bytes"`
}

// AllocationProfile deliberately omits the original observation records.
// Its digest binds the evidence stream, not the file data.
type AllocationProfile struct {
	Bins           []AllocationBin `json:"bins"`
	Observations   int             `json:"observations"`
	EvidenceSHA256 string          `json:"evidence_sha256"`
	FreeRuns       int             `json:"free_runs"`
	LargestFree    *Span           `json:"largest_free,omitempty"`
}
type AllocationReport struct {
	Profile *AllocationProfile `json:"profile,omitempty"`
	Prior   *PriorAssessment   `json:"prior,omitempty"`
	Driver  DriverSpec         `json:"driver"`
	Probe   Probe              `json:"probe"`
	Member  string             `json:"member"`
	Version string             `json:"version"`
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

// PriorFile describes direct, byte-preserving mappings on the same member
// before reformatting. Missing mappings do not describe sparse zeros.
type PriorFile struct {
	Key     FileKey       `json:"key"`
	Size    int64         `json:"size"`
	Extents []PriorExtent `json:"extents"`
}

type PriorExtent struct {
	Span
	Physical int64 `json:"physical"`
}

type PriorAssessment struct {
	Key           FileKey        `json:"key"`
	Size          int64          `json:"size"`
	Status        string         `json:"status"`
	CurrentUse    int64          `json:"current_use_bytes"`
	HistoryUse    int64          `json:"history_use_bytes"`
	VerifyContent int64          `json:"verify_content_bytes"`
	Unknown       int64          `json:"unknown_bytes"`
	Segments      []PriorSegment `json:"segments"`
}

// Segment indexes the parent allocation report. -1 means no physical map.
type PriorSegment struct {
	Span
	Physical    int64  `json:"physical"`
	Segment     int    `json:"segment"`
	Disposition string `json:"disposition"`
}
