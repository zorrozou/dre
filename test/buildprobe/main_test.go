package main

import (
	"os"
	"testing"
)

func TestRejectOtherBuild(t *testing.T) {
	path, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	if _, e = inspect("linux/amd64", path); e == nil {
		t.Fatal("accepted a different entry point")
	}
}
