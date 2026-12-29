package validate

import "testing"

func TestOnlyConsecutiveSupportedVersions(t *testing.T) {
	a := Match{Revision: 1, End: 47, Result: "structured"}
	b := Match{Revision: 2, End: 72, Result: "structured"}
	if Alternatives([]Match{a, b}) || Alternatives([]Match{a}) {
		t.Fatal("linked chain hidden")
	}
	for _, other := range []Match{
		{}, a, {End: 72, Result: "passed"}, {Revision: 3, End: 72, Result: "structured"}, {Revision: 2, End: 47, Result: "structured"}, {Revision: 2, End: 72, Back: 1, Result: "structured"}, {Revision: 2, End: 72, Result: "failed"},
	} {
		if !Alternatives([]Match{a, other}) {
			t.Fatal(other)
		}
	}
}

// An envelope and its indexed primary are distinct evidence, without
// pretending they are historical revisions or weakening ordinary ties.
func TestIndexedEnvelope(t *testing.T) {
	a := Match{End: 37, Result: "structured"}
	b := Match{End: 73, MemberEnd: 37, Result: "structured"}
	if Alternatives([]Match{a, b}) {
		t.Fatal("linked primary hidden")
	}
	for _, edit := range []func(*Match, *Match){
		func(x, y *Match) { y.MemberEnd++ }, func(x, y *Match) { y.End = x.End },
		func(x, y *Match) { x.Revision = 1; y.Revision = 2 },
		func(x, y *Match) { x.MemberEnd = 1 }, func(x, y *Match) { x.Anchor = 2 },
		func(x, y *Match) { y.Back = 1 }, func(x, y *Match) { x.Result = "failed" },
		func(x, y *Match) { y.Result = "prefix" }, func(x, y *Match) { y.MemberEnd = 0 },
	} {
		x, y := a, b
		edit(&x, &y)
		if !Alternatives([]Match{x, y}) {
			t.Fatal(x, y)
		}
	}
	if !Alternatives([]Match{a, b, b}) {
		t.Fatal("unrelated third result")
	}
}
