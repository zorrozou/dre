package contracts

import "github.com/zorrozou/dre/pkg/names"

// DriverSpec is part of the signed-off plan. Bump Version for incompatible
// cursor, discovery, ownership or mapping semantics.
type DriverSpec struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type Probe struct {
	Matched     bool   `json:"matched"`
	VolumeID    string `json:"volume_id,omitempty"`
	BlockSize   int64  `json:"block_size,omitempty"`
	Reason      string `json:"reason"`
	Unsupported string `json:"unsupported,omitempty"`
}

type Progress struct {
	Replay              *ReplayWindow `json:"replay_window,omitempty"`
	RepeatedFragments   int           `json:"repeated_fragments,omitempty"`
	RepeatedBytes       int64         `json:"repeated_bytes,omitempty"`
	Filtered            int           `json:"filtered,omitempty"`
	SuppressedFragments int           `json:"suppressed_fragments,omitempty"`
	SuppressedBytes     int64         `json:"suppressed_bytes,omitempty"`
	Driver              DriverSpec    `json:"driver"`
	Probe               Probe         `json:"probe"`
	Status              string        `json:"status"`
	Cursor              uint64        `json:"cursor"`
	Batches             int           `json:"batches"`
	Objects             int           `json:"objects"`
	Issues              []Finding     `json:"issues,omitempty"`
}

// FileKey names one stream in one object incarnation. Tree and snapshot are
// separate even when two logical views share every physical byte.
type FileKey struct {
	StorageVersion string `json:"storage_version,omitempty"`
	Volume         string `json:"volume"`
	Tree           string `json:"tree,omitempty"`
	Snapshot       string `json:"snapshot,omitempty"`
	Object         string `json:"object"`
	Generation     string `json:"generation,omitempty"`
	Stream         string `json:"stream,omitempty"`
}

// NameChange records the end of an observed directory entry. Orders
// belong to one volume-local commit sequence, never wall-clock time.
// Observed is a sighting, not necessarily the first use of the name.
type NameChange struct {
	Kind     string `json:"kind"`
	Timeline string `json:"timeline"`
	Observed uint64 `json:"observed,string"`
	Changed  uint64 `json:"changed,string"`
}

type Link struct {
	Change     NameChange     `json:"name_change,omitzero"`
	Original   names.Original `json:"original,omitzero"`
	Path       string         `json:"path"`
	Parent     string         `json:"parent,omitempty"`
	Layer      string         `json:"layer,omitempty"`
	Visibility string         `json:"visibility"`
	Proven     bool           `json:"proven"`
	Reason     string         `json:"reason"`
}

// Run maps a file-relative span to a member-relative offset or explicit state.
type Run struct {
	Span
	Unit     *Unit  `json:"unit,omitempty"`
	Member   string `json:"member,omitempty"`
	Physical int64  `json:"physical,omitempty"`
	State    State  `json:"state"`
	Reason   string `json:"reason,omitempty"`
}

type Object struct {
	// RepeatedBytes counts observed overlap in an authorized detached mapping, before reading its content.
	RepeatedBytes int64 `json:"repeated_bytes,omitempty"`
	// RequirePartial restricts a known-length historical mapping to an
	// explicitly requested partial export, even if every byte is readable.
	RequirePartial bool `json:"require_partial,omitempty"`
	// RequireDigest can restrict, but never expand, normal delivery rights.
	// This object requires a matching independent whole-file digest.
	RequireDigest bool `json:"require_digest,omitempty"`
	// Fragment gives the observed window in original file offsets. Size
	// is then the window length, not the original file length.
	Fragment      *Span     `json:"fragment,omitempty"`
	Unresolved    string    `json:"unresolved,omitempty"`
	Key           FileKey   `json:"key"`
	Status        string    `json:"status"`
	Size          int64     `json:"size"`
	Links         []Link    `json:"links,omitempty"`
	Runs          []Run     `json:"runs,omitempty"`
	Evidence      []Finding `json:"evidence,omitempty"`
	MetadataLayer string    `json:"metadata_layer,omitempty"`
	DataLayer     string    `json:"data_layer,omitempty"`
}
