package content

import (
	c "github.com/zorrozou/dre/internal/contracts"
	"strings"
	"testing"
)

func TestCaptureObservation(t *testing.T) {
	m := c.Mapping{View: "v", Kind: "nand-page"}
	for _, x := range []struct {
		a, b  string
		valid bool
	}{
		{"", "", true}, {"unchecked", "", true}, {"", "unknown", false}, {"corrected", "", false},
		{"bad", "mark\x00", false}, {"verified", strings.Repeat("a", 257), false}, {"corrected", "\xff", false},
		{"uncorrectable", "device report", true}, {"maybe", "input", false},
	} {
		m.Condition, m.Observation = x.a, x.b
		if ValidMapping(&m, 1) != x.valid {
			t.Fatal(x)
		}
	}
}
