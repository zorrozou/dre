package lvm2

import (
	"strings"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

func TestAssemblyVersion(t *testing.T) {
	id := "abcdEF-1234-5678-9012-3456-7890-abcDEF"
	p := c.LVMAssembly{View: "selected", LV: "docs", ID: id, Length: 4096, Selection: "committed", InventoryDigest: strings.Repeat("1", 64)}
	p.Group = c.LVMGroup{ID: id, Digest: strings.Repeat("0", 64), Status: "consistent", Committed: []string{"pv1"}, LVs: []c.LVMVolume{
		{ID: id, Name: "docs", Size: 4096, Visible: true, Segments: []c.LVMSegment{{Kind: "striped", Span: c.Span{Length: 4096}}}},
	}}
	layer := c.LayerSpec{Kind: "lvm2", ID: p.View, LVM: &c.LVMOptions{LV: p.LV}}
	var err error
	p.Version, err = assemblyVersion(p)
	want := digest([]byte(`{"VG":"` + id + `","LV":"` + id + `","Digest":"` + p.Group.Digest + `","Snapshot":null}`))
	if err != nil || p.Version != want || !ValidAssembly(p, layer) {
		t.Fatal(p.Version, want, err)
	}
	for _, caseID := range []string{"view", "lv", "id", "group", "digest", "sequence", "size", "kind", "missing", "method", "driver", "invalid"} {
		x := p
		a := layer
		opts := *a.LVM
		a.LVM = &opts
		switch caseID {
		case "view":
			a.ID = "different"
		case "lv":
			opts.LV = "wrong"
		case "id":
			opts.ID = "123456-7890-1234-5678-9012-3456-789012"
		case "group":
			opts.VG = "123456-7890-1234-5678-9012-3456-789012"
		case "digest":
			opts.Digest = strings.Repeat("9", 64)
		case "sequence":
			opts.Sequence = 1
		case "size":
			a.Length = 17
		case "kind":
			a.Kind = "slice"
		case "missing":
			x.Group.LVs = nil
		case "method":
			x.Selection = "pinned"
		case "driver":
			a.LVM = nil
		case "invalid":
			x.Version = "invalid"
		}
		if ValidAssembly(x, a) {
			t.Fatal(caseID)
		}
	}
}

func FuzzStoredDigest(f *testing.F) {
	f.Add(strings.Repeat("ab", 32))
	f.Add(strings.Repeat("aB", 32))
	f.Add("")
	f.Fuzz(func(t *testing.T, s string) {
		ok := len(s) == 64
		if ok {
			for _, r := range s {
				if !strings.ContainsRune("0123456789abcdef", r) {
					ok = false
					break
				}
			}
		}
		if validDigest(s) != ok {
			t.Fatal(s)
		}
	})
}
