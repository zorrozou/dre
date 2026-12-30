package job

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/source"
)

func indexTrialPlan(t *testing.T) c.PlanSpec {
	t.Helper()
	p := c.PlanSpec{Schema: c.Schema, Algorithm: c.Algorithm, Filesystems: []c.DriverSpec{{}}}
	p.Request.FromIndex = checksum([]byte("prior")) + "." + checksum([]byte("key"))
	p.Request.Read = c.Span{Offset: 3, Length: 401}
	p.Request.Storage = &c.Storage{Target: "target", Views: []c.LayerSpec{
		{ID: "parent", Kind: "linear"},
		{ID: "target", Kind: "lvm2", LVM: &c.LVMOptions{LV: "snapshot"}},
	}}
	b, e := json.Marshal(p)
	if e != nil {
		t.Fatal(e)
	}
	p.ID = checksum(b)
	return p
}

func TestIndexStopRecord(t *testing.T) {
	p := indexTrialPlan(t)
	path, object, e := source.Directory(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	s, e := Open(path, object, p.ID, true, true)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	if e = s.SaveIndexStop(p); e != nil {
		t.Fatal(e)
	}
	if e = s.SaveIndexStop(p); e == nil {
		t.Fatal("overwrote existing record")
	}
	var marker string
	st, e := s.LoadWithDigest(p.ID, &marker)
	if e != nil || !st.IndexStopped() || !reflect.DeepEqual(st, IndexStop(p)) || !ValidID(marker) || st.Digest != "" {
		t.Fatal(e, st)
	}
	q := st.Report.Summary
	if st.Cursor != 3 || q.Status != "blocked" || q.Unscanned != 401 || q.StopPhase != "index_scope" || q.StopCode != "identity_mismatch" || q.ReadBytes != 0 || q.Written != 0 {
		t.Fatal(q)
	}
	if e = s.Save(st); !errors.Is(e, c.ErrCorrupt) {
		t.Fatal("accepted refusal as ordinary job", e)
	}
	if _, e = s.Load(checksum([]byte("other"))); !errors.Is(e, c.ErrCorrupt) {
		t.Fatal("wrong task", e)
	}
	original, e := s.root.ReadFile(stateName)
	if e != nil {
		t.Fatal(e)
	}
	for i, change := range []func(*document){
		func(d *document) { d.Digest = checksum([]byte("unrelated")) },
		func(d *document) { d.Body = []byte("{}") },
		func(d *document) { d.Expanded = []byte("{}") },
		func(d *document) { d.Validation = []byte("{}") },
		func(d *document) { d.Publication = []byte("{}") },
		func(d *document) {
			d.IndexStop = bytes.Replace(d.IndexStop, []byte("snapshot"), []byte("previous"), 1)
			d.Digest = checksum(d.IndexStop)
		},
		func(d *document) {
			d.IndexStop = append(bytes.Clone(d.IndexStop[:len(d.IndexStop)-1]), []byte(",\"candidates\":[1]}")...)
			d.Digest = checksum(d.IndexStop)
		},
	} {
		var d document
		if e = json.Unmarshal(original, &d); e != nil {
			t.Fatal(e)
		}
		change(&d)
		b, e := json.Marshal(d)
		if e != nil {
			t.Fatal(e)
		}
		if e := s.root.WriteFile(stateName, b, 0600); e != nil {
			t.Fatal(e)
		}
		if _, e = s.Load(p.ID); !errors.Is(e, c.ErrCorrupt) {
			t.Fatal(i, e)
		}
	}
}

func TestIndexHintLayouts(t *testing.T) {
	p := indexTrialPlan(t)
	header := State{Plan: p, Phase: "done"}
	for _, value := range []any{
		map[string]any{"digest": "ignored", "body": header},
		map[string]any{"expanded": expandedState{Tail: header}},
		map[string]any{"publication": progress{Tail: header}},
		map[string]any{"validation": progress{Tail: header}},
	} {
		b, e := json.Marshal(value)
		if e != nil {
			t.Fatal(e)
		}
		got, ok := peekPlan(json.NewDecoder(bytes.NewReader(b)))
		if !ok || !reflect.DeepEqual(got, p) {
			t.Fatal(string(b), ok)
		}
	}
	for _, s := range []string{"", "{}", "[]", "{\"body\":null}", "{\"body\":{\"plan\":{", "{\"index_stop\":{}}"} {
		if _, ok := peekPlan(json.NewDecoder(strings.NewReader(s))); ok {
			t.Fatal(s)
		}
	}
	if indexSelection(p).lv == nil {
		t.Fatal("no volume")
	}
	for i, change := range []func(*c.PlanSpec){
		func(p *c.PlanSpec) { p.Placement = "device" },
		func(p *c.PlanSpec) { p.Request.Storage = nil },
		func(p *c.PlanSpec) { p.Request.Storage.Target = "parent" },
		func(p *c.PlanSpec) { p.Request.Storage.Views[1].LVM = nil },
		func(p *c.PlanSpec) { p.Request.Storage.Views[1].LVM.LV = "" },
		func(p *c.PlanSpec) { p.Filesystems = nil },
		func(p *c.PlanSpec) { p.Request.Storage.Members = []c.MemberSpec{{ID: "raw", Device: true}} },
	} {
		x := indexTrialPlan(t)
		change(&x)
		if indexSelection(x).lv != nil {
			t.Fatal(i)
		}
	}
}

func TestIndexHintBudget(t *testing.T) {
	s, _, _ := testCatalog(t)
	p := indexTrialPlan(t)
	b, err := json.Marshal(State{Plan: p})
	if err != nil {
		t.Fatal(err)
	}
	prefix := bytes.Repeat([]byte(" "), 2<<20)
	raw := append(append(prefix, []byte("{\"body\":")...), b...)
	if err := s.root.WriteFile(stateName, append(raw, '}'), 0600); err != nil {
		t.Fatal(err)
	}
	if s.differentSelection(p.ID, indexChoice{lv: &c.LVMOptions{LV: "different"}}) {
		t.Fatal("read past hint limit")
	}
}

func FuzzIndexPlanHint(f *testing.F) {
	for _, s := range []string{"{\"digest\":\"d\",\"body\":{\"plan\":{}}}", "{\"publication\":{\"tail\":{\"plan\":{}}}}", "[{}]", "{\"expanded\":{\"tail\":{\"plan\":{", "\""} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		if len(b) > 32768 {
			return
		}
		p, ok := peekPlan(json.NewDecoder(bytes.NewReader(b)))
		if ok {
			if _, e := json.Marshal(p); e != nil {
				t.Fatal(e)
			}
		}
	})
}
