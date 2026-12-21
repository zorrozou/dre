package content

import (
	c "github.com/zorrozou/dre/internal/contracts"
	"math"
	"testing"
)

func rebuilt(offset int64) c.Extent {
	return c.Extent{Span: c.Span{Offset: offset, Length: 20}, State: c.Rebuilt, Derivation: &c.Derivation{View: "v", Method: "raid-pq", Inputs: []c.Contribution{
		{Slot: 0, Role: "target", State: c.Missing},
		{Slot: 1, Role: "data", State: c.Unreadable},
		{Slot: 2, Role: "p", State: c.Data, SourceID: "a", Physical: offset + 1},
		{Slot: 3, Role: "q", State: c.Data, SourceID: "b", Physical: offset + 2},
	}}}
}
func TestDependencyChain(t *testing.T) {
	for _, modify := range []func(*c.Extent){
		func(x *c.Extent) { x.Derivation = nil },
		func(x *c.Extent) { x.SourceID = "unproven" },
		func(x *c.Extent) { x.Derivation.View = "" },
		func(x *c.Extent) { x.Derivation.Method = "unknown" },
		func(x *c.Extent) { x.Derivation.Inputs[1].Slot++ },
		func(x *c.Extent) { x.Derivation.Inputs[2].State = c.Missing },
		func(x *c.Extent) { x.Derivation.Inputs[0].Role = "data" },
		func(x *c.Extent) { x.Derivation.Inputs[3].Role = "p" },
		func(x *c.Extent) { x.Derivation.Inputs[3].Physical = math.MaxInt64 - 3 },
	} {
		x := rebuilt(0)
		if !Reconstructed(x) {
			t.Fatal(x)
		}
		modify(&x)
		if Reconstructed(x) {
			t.Fatal("invalid proof accepted", x)
		}
	}
	items := AppendExtent([]c.Extent{rebuilt(0)}, rebuilt(20))
	if len(items) != 1 || items[0].Length != 40 || !Reconstructed(items[0]) {
		t.Fatal(items)
	}
	shifted := rebuilt(40)
	shifted.Derivation.Inputs[2].Physical++
	if len(AppendExtent(items, shifted)) != 2 {
		t.Fatal("provenance collapsed")
	}
}

func TestStripeProofGeometry(t *testing.T) {
	x := rebuilt(0)
	valid := c.StripePosition{Logical: 200, Number: 1, Columns: 2, Chunk: 64}
	x.Derivation.Stripe = &valid
	if !Reconstructed(x) {
		t.Fatal("valid stripe rejected")
	}
	for _, bad := range []c.StripePosition{
		{Logical: 200, Number: 1, Columns: 2, Chunk: 0},
		{Logical: 200, Number: 1, Columns: 0, Chunk: 64},
		{Logical: 200, Number: 1, Columns: 3, Chunk: 64},
		{Logical: 200, Number: 2, Columns: 2, Chunk: 64},
		{Logical: 245, Number: 1, Columns: 2, Chunk: 64},
	} {
		x.Derivation.Stripe = &bad
		if Reconstructed(x) {
			t.Fatal("bad stripe", bad)
		}
	}
	x.Derivation.Stripe = &valid
	next := rebuilt(20)
	shift := valid
	next.Derivation.Stripe = &shift
	if len(AppendExtent([]c.Extent{x}, next)) != 2 {
		t.Fatal("repeated logical position coalesced")
	}
	shift.Logical += 20
	combined := AppendExtent([]c.Extent{x}, next)
	if len(combined) != 1 || !Reconstructed(combined[0]) {
		t.Fatal(combined)
	}
}
