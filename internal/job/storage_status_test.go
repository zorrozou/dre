package job

import "testing"

func TestStorageStatus(t *testing.T) {
	var st State
	r := &st.Report.Summary
	for _, code := range []string{"storage_full", "storage_quota", "file_size_limit", "other"} {
		r.StopCode = code
		r.StopPhase = "validate"
		for _, status := range []string{"interrupted", "budget_exhausted", "blocked", "completed"} {
			r.Status = status
			if st.validStop() != (status == "interrupted") {
				t.Fatal(status, code)
			}
			r.StopSaveFailed = true
			if st.validStop() {
				t.Fatal("live-only flag", code)
			}
			r.StopSaveFailed = false
		}
	}
	// A workspace stop precedes opening a fresh store. It is never a
	// checkpoint, including when someone omits the live-only flag.
	r.StopPhase, r.StopCode, r.Status = "workspace", "storage_quota", "interrupted"
	for _, flag := range []bool{false, true} {
		r.StopSaveFailed = flag
		if st.validStop() {
			t.Fatal("saved pre-open summary")
		}
	}
	r.StopCode = ""
	r.StopPhase = ""
	r.StopSaveFailed = true
	if st.validStop() {
		t.Fatal("live-only flag without reason")
	}
}
