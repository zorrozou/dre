//go:build !linux

package source

import (
	"fmt"

	c "github.com/zorrozou/dre/internal/contracts"
)

func BlockMetadata(string) (c.Origin, error) {
	return c.Origin{}, fmt.Errorf("%w: block source not supported on this host", c.ErrUnsafe)
}
