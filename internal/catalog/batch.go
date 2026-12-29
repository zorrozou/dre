package catalog

import (
	"encoding/json"
	"fmt"

	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// CheckProbe and CopyBatch are shared by the production engine and the
// external driver checks. Never let JSON repair invalid name bytes before
// validating an object's authority over a path.
func CheckProbe(p f.Probe) error {
	if p.Matched && p.VolumeID == "" || p.BlockSize < 0 || !f.ValidText(p.VolumeID, 1024) || !f.ValidText(p.Reason, 2048) || !f.ValidText(p.Unsupported, 2048) {
		return c.ErrCorrupt
	}
	return nil
}

func CopyBatch(p f.Probe, cursor uint64, limit int, b f.Batch) (f.Batch, error) {
	var out f.Batch
	if limit < 1 || limit > 128 || len(b.Objects) > limit || len(b.Issues) > 128 {
		return out, c.ErrBudget
	}
	if !b.Done && b.Next <= cursor {
		return out, fmt.Errorf("%w: non-advancing cursor", c.ErrCorrupt)
	}
	if b.Done && b.Next == 0 {
		b.Next = cursor
	}
	if b.Next < cursor {
		return out, c.ErrCorrupt
	}
	if b.Replay != nil && (!p.Matched || p.Unsupported != "" || cursor != 0 || b.Next != 0 || !b.Done || len(b.Objects) != 0 || len(b.Issues) != 0 || !b.Replay.Valid()) {
		return out, c.ErrCorrupt
	}
	for _, finding := range b.Issues {
		if !validFinding(finding) {
			return out, c.ErrCorrupt
		}
	}
	for _, obj := range b.Objects {
		if e := validateObject(obj, p); e != nil {
			return out, e
		}
	}
	encoded, e := json.Marshal(b)
	if e != nil {
		return out, e
	}
	if len(encoded) > 16<<20 {
		return out, c.ErrBudget
	}
	if e = json.Unmarshal(encoded, &out); e != nil {
		return f.Batch{}, e
	}
	return out, nil
}

func validFinding(v f.Finding) bool {
	return f.ValidText(v.Check, 128) && f.ValidText(v.Result, 128) && f.ValidText(v.Reason, 2048)
}
