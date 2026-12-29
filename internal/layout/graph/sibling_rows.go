package graph

import (
	"fmt"
	"math"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/layout/md"
)

// A parity read of any one column may depend on every member of the
// row. Bind its full logical width from the actual static assembly,
// reusing MD's checks for declared slots, events and degraded geometry.
// Never guess layout from the number of available inputs.
func siblingRow(layer c.LayerSpec, proof c.Assembly) (int64, error) {
	if proof.View != layer.ID || layer.Length != proof.Length || len(proof.Regions) != 0 {
		return 0, c.ErrGrant
	}
	switch proof.Level {
	case 1:
		// Preserve the mirror reader's independent per-byte checks and
		// its existing ability to use complementary readable fragments.
		if len(proof.Zones) != 0 {
			return 0, c.ErrGrant
		}
		return 0, nil
	case 0, 5, 6, 10:
	default:
		return 0, c.ErrGrant
	}
	if len(proof.Inventory.Inputs) != len(layer.Inputs) {
		return 0, c.ErrGrant
	}
	// The declarations have already been canonicalized. Bind identified
	// inputs individually so a second unrelated group cannot be ignored.
	for i, m := range proof.Inventory.Inputs {
		if m.ID != layer.Inputs[i] {
			return 0, c.ErrIdentity
		}
	}
	if md.CheckStaticProof(proof) != nil {
		return 0, fmt.Errorf("%w: shared volumes require a consistent static array", c.ErrGrant)
	}
	// Striping and replication map each physical byte to a single
	// logical byte. They do not couple unrelated columns via parity.
	if proof.Level == 0 || proof.Level == 10 {
		return 0, nil
	}
	a := proof.Inventory.Arrays[0]
	columns := int64(len(a.Members) - (a.Level - 4))
	if columns < 1 || a.Chunk <= 0 || a.Chunk > math.MaxInt64/columns {
		return 0, c.ErrRange
	}
	width := columns * a.Chunk
	if layer.Length%width != 0 {
		return 0, c.ErrRange
	}
	return width, nil
}
