package layout_test

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/zorrozou/dre/pkg/dre"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/layout"
)

func TestInspectLVMPartitions(t *testing.T) {
	b := make([]byte, 32768)
	mbr(b, 0, 0x8e, 8, 32)
	ctx := context.Background()
	disk := view(t, b)
	inputs := map[string]f.View{"unit": disk}
	inv, e := layout.InspectLVMPartitions(ctx, inputs, 512, layout.LVMInspectOptions{})
	if e != nil || len(inv.Disks) != 1 || len(inv.Inputs) != 1 || len(inv.Groups) != 0 || inv.Status != "unrecognized" {
		t.Fatalf("%+v %v", inv, e)
	}
	child := inv.Disks[0].Partitions[0]
	if child.Number != 1 || child.Span != (f.Span{Offset: 4096, Length: 16384}) || inv.Inputs[0].ID != child.Input || inv.Inputs[0].Size != child.Span.Length {
		t.Fatal(child)
	}
	for _, backup := range []string{"missing", "unit"} {
		if _, e = layout.InspectLVMPartitions(ctx, inputs, 512, layout.LVMInspectOptions{Backup: backup}); !errors.Is(e, f.ErrRange) {
			t.Fatal(e)
		}
	}
	backup, e := f.ReaderView(child.Input, "1", bytes.NewReader(b), int64(len(b)), nil)
	if e != nil {
		t.Fatal(e)
	}
	inputs[child.Input] = backup
	if _, e = layout.InspectLVMPartitions(ctx, inputs, 512, layout.LVMInspectOptions{Backup: child.Input}); !errors.Is(e, dre.ErrGrant) {
		t.Fatal(e)
	}
	if len(inputs) != 2 {
		t.Fatal("mutated caller's map")
	}
	delete(inputs, child.Input)
	c, cancel := context.WithCancel(ctx)
	cancel()
	if _, e = layout.InspectLVMPartitions(c, inputs, 512, layout.LVMInspectOptions{}); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	for _, items := range []map[string]f.View{nil, {"invalid": disk}, {"missing": nil}} {
		if _, e = layout.InspectLVMPartitions(ctx, items, 512, layout.LVMInspectOptions{}); !errors.Is(e, f.ErrRange) {
			t.Fatal(e)
		}
	}
}
