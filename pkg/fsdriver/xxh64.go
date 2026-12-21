package fsdriver

import (
	"hash"

	"github.com/zorrozou/dre/internal/xxh64"
)

// NewXXH64 returns a streaming classic XXH64 checksum with a fixed seed.
// Sum uses big-endian hash.Hash64 convention. Compare Sum64 to a field
// read with the byte order specified by the containing format. Never
// count unavailable input as zeros, or use this as an identity proof.
func NewXXH64(seed uint64) hash.Hash64 { return xxh64.New(seed) }
