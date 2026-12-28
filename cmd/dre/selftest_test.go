package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"testing"

	"github.com/zorrozou/dre/pkg/dre"
)

func TestMemorySelfTest(t *testing.T) {
	ctx := t.Context()
	a, e := dre.SelfTest(ctx)
	if e != nil || !a.Passed || a.Schema != 1 || a.Algorithm != dre.Algorithm || a.Mode != "memory" || a.Filesystems < 16 || a.Carvers < 42 || a.Filesystems+a.Carvers != len(dre.Drivers()) {
		t.Fatal(a, e)
	}
	want := []dre.SelfTestCheck{
		{Name: "registry", Count: a.Filesystems + a.Carvers, Passed: true},
		{Name: "filesystem_negative", Count: a.Filesystems, Passed: true},
		{Name: "carver_negative", Count: a.Carvers, Passed: true},
		{Name: "romfs", Count: 3, Passed: true},
		{Name: "records", Count: 7, Passed: true},
		{Name: "custom_rule", Count: 3, Passed: true},
		{Name: "read_scope", Count: 4, Passed: true},
	}
	if !reflect.DeepEqual(a.Checks, want) {
		t.Fatal(a)
	}
	var b bytes.Buffer
	if e = execute(ctx, []string{"selftest"}, &b, io.Discard); e != nil {
		t.Fatal(e)
	}
	var got dre.SelfTestReport
	if e = json.Unmarshal(b.Bytes(), &got); e != nil || !reflect.DeepEqual(a, got) {
		t.Fatal(got, e)
	}
	for _, s := range []string{"--source", "--output", "--driver", "--plan", "unexpected"} {
		b.Reset()
		if e = execute(ctx, []string{"selftest", s, "unexpected"}, &b, io.Discard); e == nil || b.Len() != 0 {
			t.Fatal(s, e, b.Len())
		}
	}
	child, cancel := context.WithCancel(ctx)
	cancel()
	if fail, e := dre.SelfTest(child); !errors.Is(e, context.Canceled) || fail.Passed {
		t.Fatal(fail, e)
	}
	// Self-tests can run concurrently without altering the default registry.
	for i := 0; i < 6; i++ {
		t.Run("repeat", func(t *testing.T) {
			t.Parallel()
			if other, e := dre.SelfTest(t.Context()); e != nil || !reflect.DeepEqual(other, a) {
				t.Fatal(other, e)
			}
		})
	}
}
