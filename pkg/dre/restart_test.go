package dre

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/zorrozou/dre/internal/engine"
)

// The remote integration suite invokes a test-only child. The installed
// binary cannot be made to stop at a checkpoint through these variables.
func TestStopAtViewTransition(t *testing.T) {
	if os.Getenv("DRE_REMOTE_LAB") != "1" || os.Getenv("DRE_VIEW_CHILD") != "1" {
		t.Skip("remote integration child only")
	}
	var p PlanSpec
	raw := os.Getenv("DRE_VIEW_PLAN")
	if len(raw) > 1<<20 || json.Unmarshal([]byte(raw), &p) != nil || p.ID == "" || p.ID != os.Getenv("DRE_VIEW_APPROVE") {
		t.Fatal("missing plan approval")
	}
	stage := os.Getenv("DRE_VIEW_STAGE")
	count := 0
	_, e := engine.RunWith(defaultEngine().registry, t.Context(), p, Grant{PlanID: p.ID}, false, func(name string) error {
		if name == stage {
			count++
			if os.Getenv("DRE_VIEW_SECOND") == "1" && count == 1 {
				return nil
			}
			os.Exit(73)
		}
		return nil
	})
	t.Fatalf("did not hit %q (%d): %v", stage, count, e)
}
