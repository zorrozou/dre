package contracts

// EncodedRange is a bounded stored segment. Its order in Inputs determines
// its position in the compressed stream. Never an output file offset.
type EncodedRange struct {
	Member   string `json:"member"`
	Physical int64  `json:"physical"`
	Length   int64  `json:"length"`
}

// Unit describes an independently decoded stream. A Run selects Length bytes
// at Skip in its output. Align gives the stored sector alignment, including
// zero fill after the stream. Zero means no padding is permitted.
// PrefixAlign permits leading zero padding only for LZ4, Zstandard or raw DEFLATE. Inputs
// include this prefix for digest and physical evidence purposes.
// MaxWindow optionally limits the Zstandard window or XZ dictionary.
// It is independent of file length and output size. XZ containers
// carry a single unpadded stream and may not use either alignment.
// MinDecoded is optional. Set it only when the on-disk size is rounded
// up. It must cover the complete referenced slice. No bytes are fabricated.
// ZeroTail permits only exactly MinDecoded bytes or the full DecodedSize
// with all bytes following MinDecoded already zero in decoder output.
type Unit struct {
	Codec       string         `json:"codec"`
	Inputs      []EncodedRange `json:"inputs"`
	DecodedSize int64          `json:"decoded_size"`
	MaxWindow   int64          `json:"max_window,omitempty"`
	MinDecoded  int64          `json:"min_decoded,omitempty"`
	ZeroTail    bool           `json:"zero_tail,omitempty"`
	Skip        int64          `json:"skip,omitempty"`
	Align       int64          `json:"align,omitempty"`
	PrefixAlign int64          `json:"prefix_align,omitempty"`
}

// Decoding records the full input evidence for the requested output slice.
// Inputs use encoded offsets, even for a read of only the last decoded byte.
// A failed unit has no OutputSHA256 and cannot authorize a decoded extent.
type Decoding struct {
	Codec         string   `json:"codec"`
	EncodedSize   int64    `json:"encoded_size"`
	DecodedSize   int64    `json:"decoded_size"`
	ActualSize    int64    `json:"actual_size,omitempty"`
	OutputOffset  int64    `json:"output_offset"`
	Padding       int64    `json:"padding,omitempty"`
	PrefixPadding int64    `json:"prefix_padding,omitempty"`
	InputSHA256   string   `json:"input_sha256,omitempty"`
	OutputSHA256  string   `json:"output_sha256,omitempty"`
	Inputs        []Extent `json:"inputs"`
}
