package md

import (
	"context"
	"fmt"
	"slices"
	"sort"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

type Input struct {
	ID   string
	View content.View
}

// probeWindows is shared by on-disk inspection and offline checks.
// A shortened partition must never be passed in place of its full size.
func probeWindows(bound c.Span) []c.MDProbe {
	locations := []c.MDProbe{{Version: "1.1", Offset: 0}, {Version: "1.2", Offset: 4096}, {Version: "1.0", Offset: bound.Length/4096*4096 - 8192}, {Version: "0.90", Offset: bound.Length/65536*65536 - 65536}}
	var out []c.MDProbe
	for _, p := range locations {
		p.Length = 4096
		if bound.Contains(c.Span{Offset: p.Offset, Length: p.Length}) {
			out = append(out, p)
		}
	}
	return out
}

func inputStatus(probes []c.MDProbe) string {
	valid, unreadable, bad := 0, false, false
	for _, p := range probes {
		switch p.Status {
		case "valid":
			valid++
		case "unavailable":
			unreadable = true
		case "invalid":
			bad = true
		}
	}
	switch {
	case valid > 1:
		return "ambiguous"
	case valid == 1:
		return "identified"
	case bad:
		return "invalid"
	case unreadable:
		return "unavailable"
	}

	return "unrecognized"
}

// Inspect reads only the conventional superblock windows. It does not
// search payload bytes for magic values, select a user-specified order, or
// assume that a stale spare can replace an unobserved active member.
func Inspect(ctx context.Context, inputs []Input) (c.MDInventory, error) {
	var inv c.MDInventory
	if len(inputs) < 1 || len(inputs) > maxSlots {
		return inv, c.ErrRange
	}
	inputs = slices.Clone(inputs)
	sort.Slice(inputs, func(i, j int) bool { return inputs[i].ID < inputs[j].ID })
	for i, x := range inputs {
		if e := ctx.Err(); e != nil {
			return c.MDInventory{}, e
		}
		if x.View == nil || x.ID == "" || len(x.ID) > 256 || i > 0 && x.ID == inputs[i-1].ID {
			return c.MDInventory{}, c.ErrGrant
		}
		bound := x.View.Descriptor().Read
		if !bound.Valid() || bound.Offset != 0 {
			return c.MDInventory{}, c.ErrRange
		}
		disk := c.MDInput{ID: x.ID, Size: bound.Length}
		for _, p := range probeWindows(bound) {
			b, ok, err := content.Exact(ctx, x.View, p.Offset, p.Length)
			if err != nil {
				return c.MDInventory{}, err
			}
			switch {
			case !ok:
				p.Status = "unavailable"
			case u32(b, 0) != magic:
				p.Status = "absent"
			default:
				p.Digest = hash(b)
				if p.Version == "0.90" {
					p.Record, err = legacy(b, p, bound)
				} else {
					p.Record, err = v1(b, p, bound)
				}
				if err != nil {
					p.Status = "invalid"
					p.Reason = err.Error()
				} else {
					p.Status = "valid"
				}
			}
			disk.Probes = append(disk.Probes, p)
		}
		disk.Status = inputStatus(disk.Probes)
		inv.Inputs = append(inv.Inputs, disk)
	}
	group(&inv)
	return inv, nil
}

// A current record with a superseded event number cannot count as a
// current member. Contradictory same-event records remain alternatives.
type candidate struct {
	id, version string
	r           *c.MDRecord
	blocked     bool
}

func group(inv *c.MDInventory) {
	sets := map[string][]candidate{}
	inv.Status = "consistent"
	for _, d := range inv.Inputs {
		if d.Status != "identified" {
			inv.Status = "partial"
		}
		for _, p := range d.Probes {
			if p.Status == "invalid" || p.Status == "unavailable" {
				inv.Status = "partial"
			}
			if p.Record == nil {
				continue
			}
			id := p.Record.Array
			sets[id] = append(sets[id], candidate{d.ID, p.Version, p.Record, d.Status != "identified"})
		}
	}
	var ids []string
	for id := range sets {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	if len(ids) == 0 {
		inv.Status = "unrecognized"
		return
	}
	for _, id := range ids {
		a := choose(sets[id])
		if a.Status != "consistent" {
			inv.Status = "partial"
		}
		inv.Arrays = append(inv.Arrays, a)
	}
}

func choose(set []candidate) c.MDArray {
	var latest uint64
	for _, x := range set {
		latest = max(latest, x.r.Events)
	}
	var ref candidate
	for _, x := range set {
		if x.r.Events == latest && (ref.r == nil || ref.r.Role != "active" && x.r.Role == "active") {
			ref = x
		}
	}
	r := ref.r
	a := c.MDArray{Array: r.Array, Created: r.Created, Version: ref.version, Events: latest, Status: "consistent", Clean: true, Level: r.Level, Layout: r.Layout, Chunk: r.Chunk, Component: r.Component, Members: make([]string, slotCount(r))}
	flag := func(s string) {
		if !slices.Contains(a.Issues, s) {
			a.Issues = append(a.Issues, s)
		}
	}
	ambiguous, unsupported := false, false
	bySlot := make([][]candidate, len(a.Members))
	numbers := map[int]int{}
	devices := map[string]int{}
	for _, x := range set {
		z := x.r
		if z.Created != r.Created {
			ambiguous = true
			flag("same UUID but different creation epochs")
			a.Excluded = append(a.Excluded, x.id)
			continue
		}
		if x.blocked {
			ambiguous = true
			flag("more than one valid superblock on one input")
			a.Excluded = append(a.Excluded, x.id)
			continue
		}
		if z.Events != latest {
			a.Excluded = append(a.Excluded, x.id)
			flag(fmt.Sprintf("%s: stale event %d", x.id, z.Events))
			continue
		}
		if !usableMember(z) {
			a.Excluded = append(a.Excluded, x.id)
			if z.Role != "spare" {
				flag(x.id + ": " + z.Role)
			}
			continue
		}
		if z.Role == "recovering" {
			flag(fmt.Sprintf("%s: synchronized prefix %d", x.id, z.Recovered))
		}
		if !sameChange(r, z) {
			if len(r.Issues) == 0 && len(z.Issues) == 0 {
				ambiguous = true
			} else {
				unsupported = true
			}
			flag("different reshape geometries")
			a.Excluded = append(a.Excluded, x.id)
			continue
		}
		if z.Change != nil {
			flag("reshape in progress")
		}
		if x.version != a.Version || z.Level != r.Level || z.Layout != r.Layout || z.Chunk != r.Chunk || z.Component != r.Component || z.Count != r.Count || z.RoleMap != r.RoleMap || z.Flags&4096 != r.Flags&4096 {
			ambiguous = true
			flag("inconsistent geometry or role table at same event")
			a.Excluded = append(a.Excluded, x.id)
			continue
		}
		if len(z.Issues) > 0 {
			unsupported = true
			for _, s := range z.Issues {
				flag(x.id + ": " + s)
			}
		}
		a.Clean = a.Clean && z.Clean && z.Change == nil
		bySlot[z.Slot] = append(bySlot[z.Slot], x)
		numbers[z.Number]++
		if z.Device != "" {
			devices[z.Device]++
		}
	}
	count := 0
	for slot, rows := range bySlot {
		for _, x := range rows {
			if len(rows) > 1 || numbers[x.r.Number] > 1 || devices[x.r.Device] > 1 {
				flag("duplicate slot, device number or device UUID")
				ambiguous = true
				a.Excluded = append(a.Excluded, x.id)
				continue
			}
			a.Members[slot] = x.id
			count++
		}
	}
	if count == 0 {
		a.Clean = false
		flag("no current active members")
	}
	if !a.Clean {
		flag("synchronized state not established")
	}
	switch {
	case ambiguous:
		a.Status = "ambiguous"
	case unsupported || count == 0:
		a.Status = "unsupported"
	case len(a.Issues) > 0 || count != len(a.Members):
		a.Status = "degraded"
	}
	sort.Strings(a.Excluded)
	a.Excluded = slices.Compact(a.Excluded)
	return a
}
