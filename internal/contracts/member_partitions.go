package contracts

// MemberDisk binds partition-scoped metadata observations to an authorized
// zero-based parent. The inventory never selects a partition for recovery.
type MemberDisk struct {
	ID         string            `json:"id"`
	Size       int64             `json:"size"`
	Status     string            `json:"status"`
	Scheme     string            `json:"scheme,omitempty"`
	Sector     int64             `json:"sector_size,omitempty"`
	Digest     string            `json:"layout_digest"`
	Issues     []Finding         `json:"issues,omitempty"`
	Partitions []MemberPartition `json:"partitions,omitempty"`
}

// A missing Input means the declared bounds were not completely available.
// A repeated GPT disk or partition identifier can signal a cloned source.
type MemberPartition struct {
	Number        int    `json:"number"`
	Span          Span   `json:"span"`
	Input         string `json:"input,omitempty"`
	PossibleClone bool   `json:"possible_clone,omitempty"`
}
