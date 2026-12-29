package md

import (
	"errors"
	"slices"
	"strings"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

func inspectedPair() (c.MDArray, []c.MDInput) {
	var inputs []c.MDInput
	for slot, id := range []string{"d000p00001", "d001p00001"} {
		rec := &c.MDRecord{Array: strings.Repeat("a", 32), Created: 1, Number: slot, Slot: slot, Role: "active", Events: 37, Clean: true, Level: 1, Count: 2, Component: 65536, Data: c.Span{Offset: 1048576, Length: 65536}, RoleMap: strings.Repeat("b", 64)}
		inputs = append(inputs, c.MDInput{ID: id, Size: 8 << 20, Status: "identified", Probes: []c.MDProbe{{Version: "1.2", Offset: 4096, Length: 4096, Status: "valid", Digest: strings.Repeat("1", 64), Record: rec}}})
	}
	inv := c.MDInventory{Inputs: inputs}
	group(&inv)
	return inv.Arrays[0], inputs
}

func TestProposal(t *testing.T) {
	a, in := inspectedPair()
	o, n, e := Proposal(a, in)
	if e != nil || n != 65536 || o.Array != a.Array || o.Events != a.Events || len(o.InputsSHA256) != 64 {
		t.Fatal(o, n, e)
	}
	in[0].Probes[0].Digest = strings.Repeat("2", 64)
	other, _, e := Proposal(a, in)
	if e != nil || other.InputsSHA256 == o.InputsSHA256 {
		t.Fatal(other, e)
	}
	for _, x := range []string{"a", strings.Repeat("a", 65), strings.Repeat("A", 64), strings.Repeat("-", 64)} {
		if !errors.Is(ValidateOptions(c.MDOptions{Array: a.Array, InputsSHA256: x}), c.ErrRange) {
			t.Fatal(x)
		}
	}
	if ValidateOptions(c.MDOptions{InputsSHA256: o.InputsSHA256}) == nil {
		t.Fatal("unscoped digest")
	}
	for i := 0; i < 14; i++ {
		a, in := inspectedPair()
		p := &in[0].Probes[0]
		switch i {
		case 0:
			a.Clean = false
		case 1:
			a.Excluded = []string{"spare"}
		case 2:
			slices.Reverse(in)
		case 3:
			in[0].ID = in[1].ID
		case 4:
			p.Record.Change = &c.MDChange{}
		case 5:
			p.Record.Events--
		case 6:
			p.Record.Slot = -1
		case 7:
			p.Record.Slot = len(in)
		case 8:
			p.Record.Clean = false
		case 9:
			p.Record = nil
		case 10:
			in[0].Probes = append(in[0].Probes, *p)
		case 11:
			in[0].Probes = nil
		case 12:
			p.Record.Count++
		case 13:
			p.Record.Component++
		}
		if got, n, e := Proposal(a, in); e == nil || n != 0 || got.Array != "" || got.InputsSHA256 != "" {
			t.Fatal(i, got, n, e)
		}
	}
}

func FuzzMDProposal(f *testing.F) {
	f.Add(int64(65536), int64(0), uint64(37), 0, "active", true)
	f.Add(int64(-1), int64(4096), uint64(0), -1, "spare", false)
	f.Fuzz(func(t *testing.T, component, chunk int64, events uint64, slot int, role string, clean bool) {
		a, in := inspectedPair()
		r := in[0].Probes[0].Record
		r.Component, r.Chunk, r.Events, r.Slot, r.Role, r.Clean = component, chunk, events, slot, role, clean
		_, n, e := Proposal(a, in)
		ok := component == a.Component && chunk == 0 && events == 37 && slot == 0 && role == "active" && clean
		if (e == nil) != ok || e == nil && n != 65536 || e != nil && n != 0 {
			t.Fatal(n, e)
		}
	})
}
