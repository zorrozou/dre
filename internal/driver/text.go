package driver

import (
	"fmt"
	"slices"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate/plain"
)

func TextOptions(q *c.Request) error {
	raw := slices.Contains(q.Drivers, "text")
	if !raw && !slices.Contains(q.StreamFormats, "text") {
		if q.TextBlockSize != 0 || q.TextMinScore != 0 {
			return fmt.Errorf("%w: text options need a text driver or stream check", c.ErrGrant)
		}
		return nil
	}
	if err := plain.Normalize(q); err != nil {
		return err
	}
	if raw && q.MaxRecord < q.TextBlockSize {
		return fmt.Errorf("%w: text block size exceeds max-record", c.ErrRange)
	}
	return nil
}
