package dre

import (
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/source"
)

type BlockIdentity = c.BlockIdentity

// Sources returns the input modes built for the current host.
// A Linux block source requires an explicit Request.Device opt-in and
// an already offline, kernel read-only disk. Plan does not open the disk.
func Sources() []string {
	out := []string{"regular-file", "storage-graph"}
	if source.BlockSupported() {
		out = append(out, "linux-block")
	}
	return out
}
