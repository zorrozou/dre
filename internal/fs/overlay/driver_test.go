package overlay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func orderView(t *testing.T, raw string, gaps ...f.Span) f.Volume {
	t.Helper()
	size := int64(len(raw))
	primary, e := f.ReaderView("data", "1", bytes.NewReader([]byte(raw)), size, gaps)
	if e != nil {
		t.Fatal(e)
	}
	v, e := f.NewVolume("v", "1", []f.Member{{ID: "data", Role: "data", Version: "1", Size: size, View: primary}, {ID: "back", Role: "ext4", Version: "1", Size: 32 << 20}})
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func TestIncompleteOrderIsNotAnEmptyLayer(t *testing.T) {
	const data = `{"format":"dre-overlay/1","mode":"trusted","layers":[{"id":"rw","member":"back","root":"upper"}]}`
	for _, at := range []int64{0, 11, int64(len(data)) - 1} {
		v := orderView(t, data, f.Span{Offset: at, Length: 1})
		p, err := (Driver{}).Probe(t.Context(), v)
		if !errors.Is(err, f.ErrGap) || p.Matched || !strings.Contains(err.Error(), "layer manifest") {
			t.Fatal(at, p, err)
		}
	}
	p, err := (Driver{}).Probe(t.Context(), orderView(t, "{}"))
	if !errors.Is(err, f.ErrCorrupt) || p.Matched || !strings.Contains(err.Error(), "layer manifest") {
		t.Fatal(p, err)
	}
}

func TestOrderClosedSchemaAndBinding(t *testing.T) {
	ctx := t.Context()
	o := order{Format: version, Mode: "trusted", Layers: []layer{{"rw", "back", "upper", ""}, {"ro", "back", "base", ""}}}
	data, _ := json.Marshal(o)
	raw := string(data)
	v := orderView(t, raw)
	var d Driver
	p, e := d.Probe(ctx, v)
	if e != nil || !p.Matched {
		t.Fatal(p, e)
	}
	scan, e := d.Open(ctx, v, p)
	if e != nil {
		t.Fatal(e)
	}
	out, e := scan.Next(ctx, 0, 1)
	if e != nil || !out.Done || len(out.Objects) != 0 || len(out.Issues) != 2 {
		t.Fatal(out, e)
	}
	if _, e := scan.Next(ctx, 1, 1); !errors.Is(e, f.ErrRange) {
		t.Fatal(e)
	}
	p.VolumeID = "altered"
	if _, e := d.Open(ctx, v, p); e == nil {
		t.Fatal("probe accepted")
	}
	c, cancel := context.WithCancel(ctx)
	cancel()
	if _, e := scan.Next(c, 0, 1); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	var invalid = []string{
		"{" + `"redirect_dir":true,` + strings.Replace(raw[1:], "trusted", "user", 1),
		"{" + `"redirect_dir":"on",` + raw[1:],
		"{" + `"redirect_dir":true,"redirect_dir":false,` + raw[1:],
		"{" + `"redirect_dir":true,` + strings.Replace(raw[1:], `"layers":[`, `"layers":[{"id":"third","member":"back","root":"extra"},`, 1),
		raw + raw, raw[:len(raw)-1], "{" + `"mode":"trusted",` + raw[1:], "{" + `"extension":{},` + raw[1:],
		strings.Replace(raw, "format", "FORMAT", 1), strings.Replace(raw, "trusted", "default", 1),
		strings.Replace(raw, "dre-overlay/1", "dre-overlay/2", 1),
		strings.Replace(raw, "upper", "base/overlap", 1), strings.Replace(raw, "upper", "base", 1),
		strings.Replace(raw, "upper", ".", 1), strings.Replace(raw, "upper", "/root", 1),
		strings.Replace(raw, "upper", "../base", 1), strings.Replace(raw, "upper", "a//b", 1),
		strings.Replace(raw, "upper", `bad\ud801`, 1), strings.Replace(raw, "ro\",", "rw\",", 1),
		strings.Replace(raw, "back", "data", 1), strings.Replace(raw, "back", "other", 1),
	}
	for i, s := range invalid {
		if _, e := d.Probe(ctx, orderView(t, s)); e == nil {
			t.Fatal(i, s)
		}
	}
	for _, slots := range [][]f.Slot{
		{{ID: "data", Role: "data", Size: 1}},
		{{ID: "data", Role: "data", Size: 1}, {ID: "data", Role: "ext4", Size: 1}},
		{{ID: "data", Role: "data", Size: 1}, {ID: "leg", Role: "unexpected", Size: 1}},
		{{ID: "data", Role: "data", Size: maxSize + 1}, {ID: "leg", Role: "ext4", Size: 1}},
		{{ID: "data", Role: "data", Size: 1, Missing: true}, {ID: "leg", Role: "ext4", Size: 1}},
	} {
		if d.ValidateMembers(slots) == nil {
			t.Fatal(slots)
		}
	}
}
