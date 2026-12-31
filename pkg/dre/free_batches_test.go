package dre

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"

	"github.com/zorrozou/dre/internal/engine"
)

// Test-only count of completed checkpoint writes in one approved,
// synthetic confirmed-free job. There is no production event switch.
func TestFreeBatchTrace(t *testing.T) {
	if os.Getenv("DRE_REMOTE_LAB") != "1" || os.Getenv("DRE_VIEW_CHILD") != "1" {
		t.Skip("lab helper")
	}
	var p PlanSpec
	raw := os.Getenv("DRE_VIEW_PLAN")
	if len(raw) > 1<<20 || json.Unmarshal([]byte(raw), &p) != nil || p.ID == "" || p.ID != os.Getenv("DRE_VIEW_APPROVE") || !p.Request.ScanConfirmedFree {
		t.Fatal("missing approved free-space plan")
	}
	batches := 0
	_, e := engine.RunWith(defaultEngine().registry, t.Context(), p, Grant{PlanID: p.ID}, false, func(name string) error {
		if name == "batch" {
			batches++
		}
		return nil
	})
	if e != nil {
		t.Fatal(e)
	}
	fmt.Println("DRE scan checkpoints", batches)
}
