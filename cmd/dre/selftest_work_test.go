package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/zorrozou/dre/pkg/dre"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestWorkspaceSelfTest(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	a, e := dre.SelfTestIn(ctx, dir)
	if e != nil || a.Mode != "workspace" || !a.Passed || len(a.Checks) != 13 || a.RetainedScratch != "" {
		t.Fatal(a, e)
	}
	for _, x := range a.Checks {
		if !x.Passed {
			t.Fatal(x)
		}
	}
	var buf bytes.Buffer
	if e = execute(ctx, []string{"selftest", "--work", dir}, &buf, io.Discard); e != nil {
		t.Fatal(e)
	}
	var other dre.SelfTestReport
	if e = json.Unmarshal(buf.Bytes(), &other); e != nil || !reflect.DeepEqual(a, other) {
		t.Fatal(e, other)
	}
	if _, e = dre.SelfTestIn(ctx, dir+"/absent"); !errors.Is(e, os.ErrNotExist) || strings.Contains(e.Error(), dir) {
		t.Fatal(e)
	}
	child, cancel := context.WithCancel(ctx)
	cancel()
	if x, e := dre.SelfTestIn(child, dir); x.Passed || !errors.Is(e, context.Canceled) {
		t.Fatal(x, e)
	}
	t.Cleanup(func() {
		if files, e := os.ReadDir(dir); e != nil || len(files) != 0 {
			t.Error(files, e)
		}
	})
	for i := 0; i < 6; i++ {
		t.Run("same-root", func(t *testing.T) {
			t.Parallel()
			r, e := dre.SelfTestIn(t.Context(), dir)
			if e != nil || !reflect.DeepEqual(r, a) {
				t.Fatal(r, e)
			}
		})
	}
}
