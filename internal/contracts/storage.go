package contracts

// Binding passes an independent named view to a multi-device driver.
type Binding struct {
	ID   string `json:"id"`
	Role string `json:"role"`
	View string `json:"view"`
}

type AttachmentStatus struct {
	MetadataOnly bool `json:"metadata_only,omitempty"`
	Binding
	Version string `json:"version"`
	Size    int64  `json:"size"`
	Missing bool   `json:"missing,omitempty"`
	Gaps    []Span `json:"gaps,omitempty"`
}

// Storage describes explicit physical grants and a named, immutable graph.
// All offsets on the member file are absolute. Each named input starts at zero.
type Storage struct {
	Attachments []Binding    `json:"attachments,omitempty"`
	Members     []MemberSpec `json:"members"`
	Views       []LayerSpec  `json:"views,omitempty"`
	Target      string       `json:"target"`
}

type MemberSpec struct {
	Capture      *CaptureDigest `json:"capture,omitempty"`
	Device       bool           `json:"device,omitempty"`
	ID           string         `json:"id"`
	Role         string         `json:"role,omitempty"`
	Path         string         `json:"path,omitempty"`
	Read         Span           `json:"read,omitzero"`
	Gaps         []Span         `json:"gaps,omitempty"`
	MissingBytes int64          `json:"missing_bytes,omitempty"`
}

// LayerSpec uses named inputs in the specified order. Slice offsets refer to
// the immediately preceding view. Chunk is the stripe unit of one member.
type LayerSpec struct {
	UBI    *UBIOptions   `json:"ubi,omitempty"`
	NAND   *NANDOptions  `json:"nand,omitempty"`
	QCOW2  *QCOW2Options `json:"qcow2,omitempty"`
	LVM    *LVMOptions   `json:"lvm,omitempty"`
	MD     *MDOptions    `json:"md,omitempty"`
	ID     string        `json:"id"`
	Kind   string        `json:"kind"`
	Inputs []string      `json:"inputs"`
	Offset int64         `json:"offset,omitempty"`
	Length int64         `json:"length,omitempty"`
	Chunk  int64         `json:"chunk,omitempty"`
}

// Coverage counts each logical byte once during the source fingerprint.
// Fallback is part of Direct and Conflict is part of Missing.
type Coverage struct {
	Corrected int64 `json:"corrected,omitempty"` // direct bytes marked corrected in the acquisition
	Inherited int64 `json:"inherited,omitempty"` // subset selected from a QCOW2 backing image
	Decoded   int64 `json:"decoded,omitempty"`
	Span
	Direct    int64    `json:"direct"`
	Inferred  int64    `json:"inferred,omitempty"`
	Rebuilt   int64    `json:"rebuilt"`
	KnownZero int64    `json:"known_zero"`
	Missing   int64    `json:"missing"`
	Fallback  int64    `json:"fallback"`
	Conflict  int64    `json:"conflict"`
	Evidence  []Extent `json:"evidence,omitempty"`
	Truncated bool     `json:"truncated,omitempty"`
}

// Mapping records one address translation without replacing a lower layer's
// parity evidence. Logical and Address are the starts of equal-length ranges
// in the named view and its parent. Record is in the named metadata LV.
type Mapping struct {
	Condition   string   `json:"condition,omitempty"`
	Observation string   `json:"observation,omitempty"`
	CurrentOnly bool     `json:"current_only,omitempty"` // fallback describes current read semantics only
	View        string   `json:"view"`
	Kind        string   `json:"kind"`
	Logical     int64    `json:"logical"`
	Parent      string   `json:"parent,omitempty"`
	Address     int64    `json:"address"`
	Table       string   `json:"table,omitempty"`
	Record      int64    `json:"record,omitempty"`
	Next        *Mapping `json:"next,omitempty"`
}
