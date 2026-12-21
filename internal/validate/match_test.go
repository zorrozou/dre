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
