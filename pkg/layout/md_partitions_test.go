package layout_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/layout"
)

func TestMDPartitionBounds(t *testing.T) {
	b := make([]byte, 128*512)
	for j := 0; j < 4; j++ {
		mbr(b, j, 0x83, uint32(8+j*24), 20)
	}
	ctx := context.Background()
	inputs := map[string]f.View{}
	for i := 0; i < 65; i++ {
		id := fmt.Sprintf("disk%03d", i)
		v, e := f.ReaderView(id, "test", bytes.NewReader(b), int64(len(b)), nil)
		if e != nil {
			t.Fatal(e)
		}
		inputs[id] = v
	}
	if inv, e := layout.InspectMDPartitions(ctx, inputs, 0); !errors.Is(e, f.ErrRange) || len(inv.Inputs) != 0 {
		t.Fatalf("excess partitions admitted: %v", e)
	}
	delete(inputs, "disk064")
	inv, e := layout.InspectMDPartitions(ctx, inputs, 0)
	if e != nil || len(inv.Disks) != 64 || len(inv.Inputs) != 256 || len(inv.Arrays) != 0 || inv.Status != "unrecognized" {
		t.Fatalf("boundary: %v", e)
	}
	for _, row := range inv.Inputs {
		if row.Size != 20*512 || len(row.Probes) != 3 {
			t.Fatalf("windows: %+v", row)
		}
	}
	c, cancel := context.WithCancel(ctx)
	cancel()
	if _, e = layout.InspectMDPartitions(c, inputs, 512); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	for _, items := range []map[string]f.View{nil, {"wrong": inputs["disk000"]}, {"empty": nil}} {
		if _, e = layout.InspectMDPartitions(ctx, items, 512); !errors.Is(e, f.ErrRange) {
			t.Fatal(e)
		}
	}
	if _, e = layout.InspectMDPartitions(ctx, inputs, 2048); !errors.Is(e, f.ErrRange) {
		t.Fatal(e)
	}
}

func TestMDPartitionsNoFallback(t *testing.T) {
	ctx := context.Background()
	raw := make([]byte, 64<<10)
	for _, test := range []struct {
		sectors uint32
		status  string
	}{{0, "unknown"}, {128, "degraded"}} {
		if test.sectors != 0 {
			mbr(raw, 0, 0xfd, 8, test.sectors)
		}
		v := view(t, raw)
		inv, e := layout.InspectMDPartitions(ctx, map[string]f.View{"unit": v}, 512)
		if e != nil || len(inv.Disks) != 1 || inv.Disks[0].Status != test.status || len(inv.Inputs) != 0 || inv.Status != "unrecognized" {
			t.Fatalf("unexpected inventory: %+v, %v", inv, e)
		}
	}
}
