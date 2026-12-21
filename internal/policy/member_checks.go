package policy

import (
	"encoding/hex"
	"fmt"
	"slices"
	"strings"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/layout/graph"
)

// Validate names without reading payloads. A physical source, an LV path
// and a filesystem attachment ID are different address spaces.
func normalizeMemberDigests(q *c.Request, root content.View) error {
	if len(q.MemberSHA256) == 0 {
		q.MemberSHA256 = nil
		return nil
	}
	if len(q.MemberSHA256) > 256 {
		return c.ErrBudget
	}
	if q.LayoutOnly || q.FindVolumes || q.InspectMD || q.InspectLVM {
		return fmt.Errorf("%w: member digest needs a selected input", c.ErrGrant)
	}
	allowed := map[string]bool{"data": true}
	for _, m := range graph.Companions(root) {
		allowed[m.ID] = m.Input.Descriptor().Kind != "missing"
	}
	pins := slices.Clone(q.MemberSHA256)
	slices.SortFunc(pins, func(a, b c.MemberDigest) int { return strings.Compare(a.ID, b.ID) })
	for i, d := range pins {
		if !allowed[d.ID] || i > 0 && pins[i-1].ID == d.ID {
			return fmt.Errorf("%w: duplicate or unavailable SHA-256 member", c.ErrGrant)
		}
		if len(d.SHA256) != 64 {
			return c.ErrRange
		}
		if _, e := hex.DecodeString(d.SHA256); e != nil {
			return c.ErrRange
		}
		pins[i].SHA256 = strings.ToLower(d.SHA256)
	}
	q.MemberSHA256 = pins
	return nil
}
