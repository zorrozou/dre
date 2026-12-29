package lvm2

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

func TestLVMProposal(t *testing.T) {
	ctx := context.Background()
	src, original := makeVolume(t)
	input := map[string]content.View{"disk": src}
	inv, err := Inspect(ctx, input, c.LVMInspectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	before := src.ReadBytes()
	opt, n, ids, err := Proposal(inv, inv.Groups[0].Digest, "vol")
	if err != nil || n != int64(len(original)) || !slices.Equal(ids, []string{"disk"}) || src.ReadBytes() != before {
		t.Fatal(n, ids, err)
	}
	d := c.ViewDescriptor{ID: "selected", Version: "test"}
	_, proof, err := Open(ctx, d, input, opt, n)
	layer := c.LayerSpec{ID: d.ID, Kind: "lvm2", LVM: &opt, Length: n, Inputs: ids}
	if err != nil || !ValidAssembly(proof, layer) {
		t.Fatal(err, proof)
	}
	other := strings.Repeat("a", 64)
	proof.InventoryDigest = other
	if ValidAssembly(proof, layer) {
		t.Fatal("changed inventory accepted")
	}
	opt.InventoryDigest = other
	if _, _, err = Open(ctx, d, input, opt, n); !errors.Is(err, c.ErrIdentity) {
		t.Fatal(err)
	}
	for i := 0; i < 7; i++ {
		v := opt
		switch i {
		case 0:
			v.VG = ""
		case 1:
			v.Sequence = 0
		case 2:
			v.Digest = ""
		case 3:
			v.ID = ""
		case 4:
			v.InventoryDigest = "a"
		case 5:
			v.InventoryDigest = strings.Repeat("A", 64)
		case 6:
			v.Backup = "backup"
		}
		if ValidateOptions(v) == nil {
			t.Fatal(i)
		}
	}
}

func FuzzLVMProposal(f *testing.F) {
	src, _ := makeVolume(f)
	inv, e := Inspect(context.Background(), map[string]content.View{"disk": src}, c.LVMInspectOptions{})
	if e != nil {
		f.Fatal(e)
	}
	g := inv.Groups[0]
	f.Add("vol", g.Sequence, g.PVs[0].Input, g.LVs[0].Size, true)
	f.Add("other", uint64(0), "", int64(-1), false)
	f.Fuzz(func(t *testing.T, lv string, seq uint64, parent string, n int64, visible bool) {
		trial := inv
		trial.Groups = slices.Clone(inv.Groups)
		v := &trial.Groups[0]
		v.Sequence = seq
		v.LVs = slices.Clone(g.LVs)
		v.LVs[0].Size = n
		v.LVs[0].Visible = visible
		v.PVs = slices.Clone(g.PVs)
		v.PVs[0].Input = parent
		opt, length, ids, e := Proposal(trial, g.Digest, lv)
		want := lv == "vol" && seq == g.Sequence && parent == "disk" && n == g.LVs[0].Size && visible
		if (e == nil) != want || e == nil && (length != n || opt.ID != g.LVs[0].ID || !slices.Equal(ids, []string{"disk"})) || e != nil && (length != 0 || len(ids) != 0 || opt.InventoryDigest != "") {
			t.Fatal(length, ids, e)
		}
	})
}
