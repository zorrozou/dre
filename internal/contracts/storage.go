package contracts

// Binding passes an independent named view to a multi-device driver.
type Binding struct {
	ID   string `json:"id"`
	Role string `json:"role"`
	View string `json:"view"`
}

type AttachmentStatus struct {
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
	ID           string `json:"id"`
	Role         string `json:"role,omitempty"`
	Path         string `json:"path,omitempty"`
	Read         Span   `json:"read,omitzero"`
	Gaps         []Span `json:"gaps,omitempty"`
	MissingBytes int64  `json:"missing_bytes,omitempty"`
}

// LayerSpec uses named inputs in the specified order. Slice offsets refer to
// the immediately preceding view. Chunk is the stripe unit of one member.
type LayerSpec struct {
	ID     string   `json:"id"`
	Kind   string   `json:"kind"`
	Inputs []string `json:"inputs"`
	Offset int64    `json:"offset,omitempty"`
	Length int64    `json:"length,omitempty"`
	Chunk  int64    `json:"chunk,omitempty"`
}
