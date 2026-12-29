package dre

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestListStorageChoices(t *testing.T) {
	for _, md := range []bool{false, true} {
		ctx := t.Context()
		q := Request{Source: filepath.Join(t.TempDir(), "image"), Output: t.TempDir(), Work: t.TempDir(),
			InspectMD: md, MemberPartitions: md, InspectLVM: !md}
		if e := os.WriteFile(q.Source, make([]byte, 1<<20), 0400); e != nil {
			t.Fatal(e)
		}
		plan, e := Plan(q)
		if e != nil {
			t.Fatal(md, e)
		}
		if _, e = ListStorageChoices(ctx, plan, ChoiceQuery{}); e == nil {
			t.Fatal("unrun")
		}
		if _, e = Run(ctx, plan, Grant{PlanID: plan.ID}); e != nil {
			t.Fatal(e)
		}
		if e = os.Remove(q.Source); e != nil {
			t.Fatal(e)
		}
		first, e := ListStorageChoices(ctx, plan, ChoiceQuery{})
		if e != nil || first.Total != 0 || first.Next != 0 || len(first.Snapshot) != 64 || first.Status == "" || md != (first.Mode == "md") {
			t.Fatal(first, e)
		}
		next, e := ListStorageChoices(ctx, plan, ChoiceQuery{Snapshot: first.Snapshot, Limit: 128})
		if e != nil || !reflect.DeepEqual(first, next) {
			t.Fatal(next, e)
		}
		check := func(ctx context.Context, p PlanSpec, q ChoiceQuery, want error) {
			t.Helper()
			got, e := ListStorageChoices(ctx, p, q)
			if !errors.Is(e, want) || !reflect.DeepEqual(got, StorageChoices{}) {
				t.Fatal(got, e, want)
			}
		}
		for _, bad := range []ChoiceQuery{{Limit: -1}, {Limit: 129}, {Offset: -1}, {Offset: 1}, {Offset: 1, Snapshot: first.Snapshot},
			{Offset: 1<<21 + 1, Snapshot: first.Snapshot}, {Snapshot: "abc"}} {
			check(ctx, plan, bad, ErrRange)
		}
		check(ctx, plan, ChoiceQuery{Snapshot: strings.Repeat("0", 64)}, ErrIdentity)
		stopped, cancel := context.WithCancel(ctx)
		cancel()
		check(stopped, plan, ChoiceQuery{}, context.Canceled)
		plan.Request.Source += "x"
		check(ctx, plan, ChoiceQuery{}, ErrGrant)
	}
}
