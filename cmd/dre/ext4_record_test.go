package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"testing"
)

func TestRawRecordOptIn(t *testing.T) {
	input := bytes.Repeat([]byte{0}, 65536+10)
	request := func(ctx context.Context, args ...string) (int, error) {
		r := bytes.NewReader(input)
		f := flag.NewFlagSet("record", flag.ContinueOnError)
		f.SetOutput(io.Discard)
		var out bytes.Buffer
		e := ext4Record(ctx, f, func() error { return f.Parse(args) }, json.NewEncoder(&out), r)
		if e == nil || out.Len() != 0 {
			t.Fatal("invalid input accepted")
		}
		return len(input) - r.Len(), e
	}
	for _, args := range [][]string{
		{"--raw-linux"}, {"--include-live", "--raw-linux", "--inode", "2"},
		{"--raw-linux", "--include-live", "--allow-unchecked"}, {"--raw-linux", "--include-live", "--assume-classic"},
		{"--include-live", "--inode", "13", "--assume-classic"}, {"--include-live", "--inode", "14", "--sample-sha256", "bad"},
	} {
		if used, _ := request(t.Context(), args...); used != 0 {
			t.Fatal(args, used)
		}
	}
	if n, _ := request(t.Context(), "--include-live", "--raw-linux"); n != 65537 {
		t.Fatal(n)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if n, e := request(ctx, "--include-live", "--raw-linux"); n != 0 || !errors.Is(e, context.Canceled) {
		t.Fatal(n, e)
	}
}
