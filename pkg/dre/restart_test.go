package dre

import (
	"encoding/json"
	"os"
	"strconv"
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
	at := 1
	if os.Getenv("DRE_VIEW_SECOND") == "1" {
		at = 2
	}
	if v := os.Getenv("DRE_VIEW_AT"); v != "" {
		n, e := strconv.Atoi(v)
		if e != nil || n < 1 || n > 100000 {
			t.Fatal("invalid event number")
		}
		at = n
	}
	_, e := engine.RunWith(defaultEngine().registry, t.Context(), p, Grant{PlanID: p.ID}, false, func(name string) error {
		if name == stage {
			count++
			if count < at {
				return nil
			}
			os.Exit(73)
		}
		return nil
	})
	t.Fatalf("did not hit %q (%d): %v", stage, count, e)
}
