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
	r.StopCode = ""
	r.StopPhase = ""
	r.StopSaveFailed = true
	if st.validStop() {
		t.Fatal("live-only flag without reason")
	}
}
