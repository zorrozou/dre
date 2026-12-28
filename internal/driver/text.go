package driver

import (
	"fmt"
	"slices"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate/plain"
)

func CarveOptions(q *c.Request) error {
	rawHint := slices.Contains(q.Drivers, "translog-hint")
	if rawHint || slices.Contains(q.StreamFormats, "translog-hint") {
		if q.HintBlockSize == 0 {
			q.HintBlockSize = 4096
		}
		n := q.HintBlockSize
		if n < 512 || n > 65536 || n&(n-1) != 0 || rawHint && n > q.MaxRecord {
			return fmt.Errorf("%w: invalid hint block size or record limit", c.ErrRange)
		}
	} else if q.HintBlockSize != 0 {
		return fmt.Errorf("%w: hint block size needs translog-hint", c.ErrGrant)
	}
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
