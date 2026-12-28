package main

import (
	"encoding/json"
	"io"
	"os"
	"runtime"
	"testing"
	"time"
)

// Optional in-process Linux counters around the normal CLI entry.
// This callback exists only in a test executable.
func TestMeasureCheckpoint(t *testing.T) {
	if os.Getenv("DRE_REMOTE_LAB") != "1" || runtime.GOOS != "linux" || os.Getenv("DRE_LAB_MEASURE") == "" {
		t.Skip("manual scale measurement")
	}
	var args []string
	if e := json.Unmarshal([]byte(os.Getenv("DRE_LAB_MEASURE")), &args); e != nil || len(args) != 5 || args[0] != "run" || args[1] != "--plan" || args[3] != "--approve" {
		t.Fatal("missing explicit test plan")
	}
	get := func() string {
		b, e := os.ReadFile("/proc/self/io")
		if e != nil {
			t.Fatal(e)
		}
		return string(b)
	}
	a := get()
	start := time.Now()
	if e := execute(t.Context(), args, io.Discard, io.Discard); e != nil {
		t.Fatal(e)
	}
	ms := time.Since(start).Seconds() * 1000
	b := get()
	if e := json.NewEncoder(os.Stdout).Encode([]any{a, b, ms}); e != nil {
		t.Fatal(e)
	}
}
