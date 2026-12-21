package contracts

// FlashGeometry describes one captured raw device. Each main page has
// SpareSize adjacent bytes, unless a separate spare member is provided.
type FlashGeometry struct {
	PageSize      int64 `json:"page_size"`
	SpareSize     int64 `json:"spare_size,omitempty"`
	PagesPerBlock int64 `json:"pages_per_block"`
}

// FlashMark is a trusted acquisition note about a particular page or
// eraseblock. It is not an instruction to repair any source bytes.
type FlashMark struct {
	Area      string `json:"area"`
	Index     int64  `json:"index"`
	Condition string `json:"condition"`
	Source    string `json:"source"`
}
type NANDOptions struct {
	Area string `json:"area,omitempty"`
	FlashGeometry
	Marks []FlashMark `json:"marks,omitempty"`
}
