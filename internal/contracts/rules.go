package contracts

// FileRule is a portable bounded signature, never a script or a path.
// Exactly one size strategy applies: fixed_bytes, length, or a unique
// footer between min_bytes and max_bytes. A fixed or encoded size may
// also require a footer at that exact end.
type FileRule struct {
	Name   string      `json:"name"`
	Header string      `json:"header_hex"`
	Mask   string      `json:"mask_hex,omitempty"`
	Offset int64       `json:"offset,omitempty"`
	Fixed  int64       `json:"fixed_bytes,omitempty"`
	Length *RuleLength `json:"length,omitempty"`
	Footer string      `json:"footer_hex,omitempty"`
	Min    int64       `json:"min_bytes,omitempty"`
	Max    int64       `json:"max_bytes,omitempty"`
}

// RuleLength reads one unsigned integer relative to the presumed file
// start and adds Adjust to obtain the total number of bytes, footer included.
type RuleLength struct {
	Offset int64  `json:"offset"`
	Width  int    `json:"width"`
	Order  string `json:"order"`
	Adjust int64  `json:"adjust,omitempty"`
}
