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
	if proof.View != layer.ID || layer.Length != proof.Length || len(proof.Regions) != 0 || len(proof.Zones) != 0 {
		return 0, c.ErrGrant
	}
	switch proof.Level {
	case 1:
		return 0, nil
	case 5, 6:
	default:
		return 0, c.ErrGrant
	}
	if len(proof.Inventory.Arrays) != 1 || len(proof.Inventory.Inputs) != len(layer.Inputs) {
		return 0, c.ErrGrant
	}
	a := proof.Inventory.Arrays[0]
	if a.Level != proof.Level || a.Array == "" || a.Array != proof.Array {
		return 0, c.ErrGrant
	}
	// The declarations have already been canonicalized. Bind identified
	// inputs individually so a second unrelated group cannot be ignored.
	for i, m := range proof.Inventory.Inputs {
		if m.ID != layer.Inputs[i] {
			return 0, c.ErrIdentity
		}
	}
	var missing []int
	for i, id := range a.Members {
		if id == "" {
			missing = append(missing, i)
		}
	}
	columns := int64(len(a.Members) - (a.Level - 4))
	if columns < 1 || a.Chunk <= 0 || a.Chunk > math.MaxInt64/columns {
		return 0, c.ErrRange
	}
	width := columns * a.Chunk
	_, length, e := md.Proposal(a, proof.Inventory.Inputs, missing...)
	if e != nil || length <= 0 || length != layer.Length || length%width != 0 {
		return 0, fmt.Errorf("%w: shared volumes require a consistent static parity layout", c.ErrGrant)
	}
	return width, nil
}
