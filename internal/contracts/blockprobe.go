package contracts

// BlockExample identifies one independently checked starting page. Its
// fingerprint is for the page, not a digest of a recovered file.
type BlockExample struct {
	Format     string `json:"format,omitempty"`
	Offset     int64  `json:"offset"`
	PageSHA256 string `json:"page_sha256"`
}

// BlockFormatEvidence identifies one explicitly requested proof. One
// geometry may have multiple roots or mappings in the same format.
type BlockFormatEvidence struct {
	Format       string `json:"format"`
	CheckedRoots int    `json:"matching_roots"`
	Hits         int    `json:"verified_prefixes"`
}

// BlockEvidence describes one attempted geometry. Hits count complete
// logical prefixes after physical deduplication. Several roots can support
// the same prefix. A marker alone never counts as a positive geometry.
type BlockEvidence struct {
	Formats       []BlockFormatEvidence `json:"formats,omitempty"`
	BlockSize     int64                 `json:"block_size"`
	ReadablePages int64                 `json:"readable_pages"`
	MissingPages  int64                 `json:"missing_pages"`
	TrailingBytes int64                 `json:"trailing_bytes"`
	Markers       int64                 `json:"markers"`
	Pages         int                   `json:"decoded_pages"`
	Roots         int                   `json:"roots"`
	Rejected      int                   `json:"rejected_roots"`
	CheckedRoots  int                   `json:"matching_roots"`
	Hits          int                   `json:"verified_prefixes"`
	MultipleEnds  int                   `json:"multiple_endings"`
	Limited       int                   `json:"limited"`
	Unavailable   int                   `json:"unavailable"`
	CheckedBytes  int64                 `json:"checked_logical_bytes"`
	Basis         string                `json:"basis"`
	Examples      []BlockExample        `json:"examples,omitempty"`
}

// BlockDecision is intentionally scoped to one requested set of block
// sizes. An incomplete survey never has a selected size.
type BlockDecision struct {
	Selection string  `json:"selection"`
	Matching  []int64 `json:"matching_block_sizes,omitempty"`
	Selected  int64   `json:"selected_block_size,omitempty"`
	Reason    string  `json:"reason"`
}
