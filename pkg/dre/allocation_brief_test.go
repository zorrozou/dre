package dre_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/zorrozou/dre/pkg/dre"
)

func TestSavedAllocation(t *testing.T) {
	dir := t.TempDir()
	path, work, out := filepath.Join(dir, "source"), filepath.Join(dir, "work"), filepath.Join(dir, "out")
	for _, d := range []string{work, out} {
		if e := os.Mkdir(d, 0700); e != nil {
			t.Fatal(e)
		}
	}
	if e := os.WriteFile(path, make([]byte, 32768), 0600); e != nil {
		t.Fatal(e)
	}
	p, e := dre.Plan(dre.Request{Source: path, Work: work, Output: out, Drivers: []string{"ext4"}, InspectAllocation: dre.Span{Offset: 127, Length: 3017}, AllocationBins: 5})
	if e != nil {
		t.Fatal(e)
	}
	r, e := dre.Run(t.Context(), p, dre.Grant{PlanID: p.ID})
	if e != nil || r.Allocation == nil || r.Allocation.Status != "not_matched" {
		t.Fatal(r, e)
	}
	for _, v := range []string{path, out} {
		if e = os.Rename(v, v+".offline"); e != nil {
			t.Fatal(e)
		}
	}
	q := dre.AllocationBriefQuery{Limit: 3}
	a, e := dre.QueryAllocationBrief(t.Context(), work, p.ID, q)
	if e != nil || a.JobID != p.ID || len(a.Snapshot) != 64 || a.Status != "partial" || a.CheckedNow || a.AllocationStatus != "not_matched" || a.Unknown != 3017 || len(a.MostFree) != 0 || a.BinCount != 5 {
		t.Fatal(a, e)
	}
	q.Snapshot = a.Snapshot
	b, e := dre.QueryAllocationBrief(t.Context(), work, p.ID, q)
	if e != nil || !reflect.DeepEqual(a, b) {
		t.Fatal(a, b, e)
	}
	deny := func(ctx context.Context, q dre.AllocationBriefQuery, want error) {
		v, e := dre.QueryAllocationBrief(ctx, work, p.ID, q)
		if !errors.Is(e, want) || !reflect.DeepEqual(v, dre.AllocationBrief{}) {
			t.Fatal(v, e, want)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	deny(ctx, q, context.Canceled)
	q.Snapshot = strings.Repeat("0", 64)
	deny(t.Context(), q, dre.ErrIdentity)
	q.Snapshot = "x"
	deny(t.Context(), q, dre.ErrRange)
	for _, i := range []int{-1, 17} {
		deny(t.Context(), dre.AllocationBriefQuery{Limit: i}, dre.ErrRange)
	}
	fmt.Println("IX02h api", a.BinCount, a.Unknown, "offline", 5)
}
