package contracts

// StreamReport belongs to a single logical object. It records validation
// observations, never an instruction to export or rename any bytes.
type StreamReport struct {
	Range   Span           `json:"range"`
	Markers int            `json:"markers"`
	Gaps    []Span         `json:"gaps,omitempty"`
	Records []StreamRecord `json:"records,omitempty"`
}

// StreamRecord references offsets in the supplied logical view. A match
// inside a file has no independent identity, path or delivery permission.
type StreamRecord struct {
	Driver   string       `json:"driver"`
	Region   Span         `json:"region"`
	Anchor   int64        `json:"anchor,omitempty"`
	Codec    string       `json:"codec,omitempty"`
	Header   FormatHeader `json:"format_header,omitzero"`
	Revision int          `json:"revision,omitempty"`
	Readable int64        `json:"readable"`
	Result   string       `json:"result"`
	Grade    string       `json:"grade"`
	Reason   string       `json:"reason"`
}
