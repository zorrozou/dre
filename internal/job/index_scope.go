package job

import (
	"bytes"
	"encoding/json"
	"io"
	"slices"
	"strings"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/layout/graph"
	"github.com/zorrozou/dre/internal/policy"
	"github.com/zorrozou/dre/internal/safefs"
)

// Inspect only choices that can be compared without consulting the
// current member contents. Matching choices never authorize reuse.
type indexChoice struct {
	gaps               indexGaps
	lv                 *c.LVMOptions
	method, point      string
	capture            []c.CaptureMatch
	captureOK, carving bool
}

func indexSelection(p c.PlanSpec) indexChoice {
	var choice indexChoice
	q := p.Request
	if p.Placement != "" || q.Device || len(p.Filesystems) == 0 && !p.HasCarvers() {
		return choice
	}
	choice.gaps = declaredGaps(q, p.HasCarvers())
	if g := q.Storage; g != nil {
		for _, m := range g.Members {
			if m.Device {
				return choice
			}
		}
		// Compare only declarations already encoded in the two plans.
		// A valid empty manifest means the physical check was not requested.
		// A missing or malformed scope offers no basis for an early decision.
		if len(g.Members) > 0 && q.VerifyCapture == strings.Contains(p.Algorithm, c.CaptureVersion) {
			if pins, _, err := graph.CaptureManifest(q); err == nil {
				choice.capture, choice.captureOK, choice.carving = pins, true, p.HasCarvers()
			}
		}
		if len(p.Filesystems) == 0 {
			return choice
		}
		if g.Target != "" {
			for _, edge := range g.Views {
				if edge.ID == g.Target && edge.Kind == "lvm2" && edge.LVM != nil && edge.LVM.LV != "" {
					choice.lv = edge.LVM
					break
				}
			}
		}
	} else if q.Source == "" {
		return choice
	}
	// For a sole explicit filesystem method, an unpinned plan and a
	// specific sequence (including "0") have different authority. Do not
	// try to compare methods or infer support from a driver name.
	if len(p.Filesystems) == 1 && len(q.Drivers) == 1 && q.Drivers[0] == p.Filesystems[0].Name &&
		len(q.Methods) == 1 && strings.HasPrefix(q.Methods[0], q.Drivers[0]+".") &&
		(q.ReplayAt != "") == strings.Contains(p.Algorithm, c.ReplayPointVersion) {
		choice.method, choice.point = q.Methods[0], q.ReplayAt
	}
	return choice
}

func (a indexChoice) eligible() bool {
	return a.lv != nil || a.method != "" || a.captureOK || a.gaps.read.Valid()
}
func (a indexChoice) conflicts(b indexChoice) bool {
	return a.gaps.conflicts(b.gaps) || a.lv != nil && b.lv != nil && *a.lv != *b.lv ||
		a.method != "" && a.method == b.method && a.point != b.point ||
		a.captureOK && b.captureOK && a.carving == b.carving && !slices.Equal(a.capture, b.capture)
}

// Read just a bounded prefix to avoid loading a large inventory twice.
// A prefix is a hint to do a full load, never a reason to reject, trust,
// or use a stored index. Unsupported layouts take the normal path.
func peekPlan(d *json.Decoder) (c.PlanSpec, bool) {
	var plan c.PlanSpec
	const (
		envelope = iota
		pages
		state
	)
	stage := envelope
	for depth := 0; depth < 3; depth++ {
		token, e := d.Token()
		if e != nil || token != json.Delim('{') {
			break
		}
		inside := false
		for i := 0; i < 10 && d.More(); i++ {
			t, e := d.Token()
			key, ok := t.(string)
			if e != nil || !ok {
				return plan, false
			}
			switch {
			case stage == envelope && key == "body", stage == pages && key == "tail":
				stage, inside = state, true
			case stage == envelope && (key == "expanded" || key == "validation" || key == "publication"):
				stage, inside = pages, true
			case stage == state && key == "plan":
				if d.Decode(&plan) != nil {
					return c.PlanSpec{}, false
				}
				return plan, true
			default:
				if d.Decode(new(json.RawMessage)) != nil {
					return plan, false
				}
			}
			if inside {
				break
			}
		}
		if !inside {
			break
		}
	}
	return plan, false
}

func (s *Store) differentSelection(id string, choice indexChoice) bool {
	f, e := safefs.OpenRegular(s.root, stateName)
	if e != nil {
		return false
	}
	defer f.Close()
	p, ok := peekPlan(json.NewDecoder(io.LimitReader(f, 2<<20)))
	return ok && p.ID == id && choice.conflicts(indexSelection(p))
}

// ConflictingIndex checks volume, replay, declared gaps and capture selections.
// The caller must verify the index seal before declining a request. On a
// possible match the usual checks still verify the record and image.
// Never use paths from an old record for a member read.
func ConflictingIndex(p c.PlanSpec) *State {
	index := p.Request.FromIndex
	if index == "" {
		return nil
	}
	choice := indexSelection(p)
	id, seal, ok := strings.Cut(index, ".")
	if !choice.eligible() || !ok || !ValidID(id) || !ValidID(seal) || id == p.ID {
		return nil
	}
	s, e := Open(p.Request.Work, p.WorkObject, id, false, false)
	if e != nil {
		return nil
	}
	defer s.Close()
	if !s.differentSelection(id, choice) {
		return nil
	}
	st, e := s.Load(id)
	if e != nil || st.Phase != "done" || !st.Plan.Request.SaveIndex || st.Plan.Request.Work != p.Request.Work || st.Plan.WorkObject != p.WorkObject || !policy.BoundPlan(st.Plan, c.Grant{PlanID: id}) {
		return nil
	}
	summary := st.Report.Summary
	if summary.IndexID != index || (summary.Status != "completed" && summary.Status != "partial") {
		return nil
	}
	if !choice.conflicts(indexSelection(st.Plan)) {
		return nil
	}
	return st
}

const indexStopPhase = "index_scope"

// An early refusal has no source digest or volume evidence. Store only the
// approved plan in its own envelope. Reconstruct the empty report instead
// of accepting counters, candidates, cursors, or receipts from disk.
func IndexStop(p c.PlanSpec) *State {
	return &State{
		Plan: p, Phase: indexStopPhase, Cursor: p.Request.Read.Offset,
		Report: c.Report{Summary: c.Summary{
			JobID: p.ID, Status: "blocked", StopPhase: indexStopPhase,
			StopCode: "identity_mismatch", Unscanned: p.Request.Read.Length,
		}},
	}
}

func (st *State) IndexStopped() bool { return st.Phase == indexStopPhase && st.Digest == "" }

func stopPlan(p c.PlanSpec, id string) bool {
	old, seal, ok := strings.Cut(p.Request.FromIndex, ".")
	return ok && ValidID(old) && ValidID(seal) && old != id && indexSelection(p).eligible() && p.Request.Read.Valid() && validCapacity(p, id) && policy.BoundPlan(p, c.Grant{PlanID: id})
}

func (s *Store) SaveIndexStop(p c.PlanSpec) error {
	if s.lock == nil {
		return c.ErrGrant
	}
	if !stopPlan(p, p.ID) {
		return c.ErrCorrupt
	}
	if e := safefs.Absent(s.root, stateName); e != nil {
		return e
	}
	raw, e := json.Marshal(p)
	if e != nil {
		return e
	}
	b, e := json.Marshal(document{Digest: checksum(raw), IndexStop: raw})
	if e != nil {
		return e
	}
	if len(b) > MaxState {
		return ErrCheckpointSize
	}
	return safefs.Replace(s.root, stateName, b)
}

func (d document) loadIndexStop(id string, digest *string) (*State, error) {
	raw := d.IndexStop
	var p c.PlanSpec
	// BoundPlan caps the encoding without the 64-byte plan ID at 1 MiB.
	if len(d.Body)+len(d.Publication)+len(d.Validation)+len(d.Expanded) != 0 ||
		len(raw) > (1<<20)+64 || d.Digest != checksum(raw) || json.Unmarshal(raw, &p) != nil || !stopPlan(p, id) {
		return nil, c.ErrCorrupt
	}
	canonical, e := json.Marshal(p)
	if e != nil || !bytes.Equal(raw, canonical) {
		return nil, c.ErrCorrupt
	}
	if digest != nil {
		*digest = d.Digest
	}
	return IndexStop(p), nil
}
