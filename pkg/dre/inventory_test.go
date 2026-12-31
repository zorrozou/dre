package dre

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"reflect"
	"strings"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestInventoryLimits(t *testing.T) {
	valid := strings.Repeat("a", 64)
	ref := VersionRef{JobID: valid}
	jobs := []VersionRef{ref}
	for _, q := range []InventoryQuery{
		{}, {Jobs: []VersionRef{{JobID: "."}}}, {Jobs: []VersionRef{{JobID: valid, Snapshot: "invalid"}}},
		{Jobs: []VersionRef{ref, ref}}, {Jobs: jobs, Limit: 257}, {Jobs: jobs, Limit: -1}, {Jobs: jobs, Offset: 1},
		{Jobs: jobs, Offset: -1, Token: valid}, {Jobs: jobs, Token: "-"}, {Jobs: jobs, Summary: true, Limit: 1},
	} {
		p, err := QueryInventory(t.Context(), "missing", q)
		if !errors.Is(err, ErrRange) || !reflect.DeepEqual(p, InventoryPage{}) {
			t.Fatal(p, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := QueryInventory(ctx, "missing", InventoryQuery{Jobs: jobs}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	var refs []VersionRef
	for i := 0; i <= MaxInventoryJobs; i++ {
		refs = append(refs, VersionRef{JobID: fmt.Sprintf("%064x", i)})
		if (InventoryQuery{Jobs: refs, Offset: math.MaxInt, Token: valid}).valid() != (i < MaxInventoryJobs) {
			t.Fatal(i)
		}
	}
	totals := InventoryTotals{Bytes: math.MaxInt64 - 1, Labels: math.MaxInt64 - 1}
	if err := totals.addInventory(InventoryTotals{Bytes: 1, Labels: 1}); err != nil {
		t.Fatal(err)
	}
	for _, one := range []InventoryTotals{{Bytes: 1}, {Labels: 1}, {Labels: -1}, {Bytes: -1}} {
		before := totals
		if err := totals.addInventory(one); !errors.Is(err, ErrBudget) || totals != before {
			t.Fatal(err, totals)
		}
	}
}

// More than the display limit of QueryVersions. None of the ambiguous or
// out-of-scope names can create either a confirmed label or a conflict.
func TestInventoryLabels(t *testing.T) {
	a := newMemoryInventory()
	if err := a.label("x", ""); !errors.Is(err, ErrCorrupt) {
		t.Fatal(err)
	}
	link := f.Link{Path: "dir/x", Visibility: f.Visible, Reason: "mapping", Proven: true}
	obj := Object{Links: []f.Link{link, link}}
	for i := 0; i < 20; i++ {
		v := link
		v.Path = fmt.Sprintf("dir/y%d", i)
		obj.Links = append(obj.Links, v)
	}
	for i := 0; i < 7; i++ {
		v := link
		v.Path = fmt.Sprintf("dir/z%d", i)
		switch i {
		case 0:
			v.Path = "dir2/z"
		case 1:
			v.Proven = false
		case 2:
			v.Visibility = f.Hidden
		case 3:
			v.Visibility = f.Unknown
		case 4:
			v.Reason = ""
		case 5:
			v.Original.Hex = "80"
		case 6:
			v.Path = "dir/../z"
		}
		obj.Links = append(obj.Links, v)
	}
	r := Receipt{SHA256: strings.Repeat("b", 64)}
	for n := 0; n < 5; n++ {
		r.Logical.Length = int64(n / 2)
		if err := a.whole(n, 0, &r, "mapped", false, n == 0); err != nil {
			t.Fatal(err)
		}
		for _, stream := range []string{"", "alternate"} {
			obj.Key.Stream = stream
			if n, err := inventoryLabels(&obj, "dir", a); err != nil || n != 21 {
				t.Fatal(n, err)
			}
		}
	}
	if len(a.labels) != 42 || a.conflicts != 42 || len(a.entries) != 3 || a.entries[0].SharedMapping != 1 {
		t.Fatal(a)
	}
	a.labelBytes = MaxInventoryLabelBytes
	if err := a.label("dir/x", ""); err != nil {
		t.Fatal(err)
	}
	if err := a.label("dir/new", ""); !errors.Is(err, ErrBudget) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := a.page(ctx, InventoryQuery{}, &InventoryPage{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestInventoryPartial(t *testing.T) {
	a, err := summarize(t.Context(), sampleCheckpoint(), strings.Repeat("a", 64))
	if err != nil {
		t.Fatal(err)
	}
	var totals InventoryTotals
	idx := newMemoryInventory()
	if err := a.inventory(t.Context(), 0, idx, &totals); err != nil || totals.Receipts != 2 || totals.Fragments != 2 || totals.Bytes != 5 || len(idx.entries) != 0 {
		t.Fatal(err, totals)
	}
}

// A large reducer test is opt-in. It isolates grouping cost from checkpoint
// decoding, filesystem scans, source reads and output writing.
func TestInventoryCapacity(t *testing.T) {
	if os.Getenv("DRE_INVENTORY_SCALE") != "1" {
		t.Skip("large inventory")
	}
	idx := newMemoryInventory()
	for pass := 0; pass < 2; pass++ {
		for i := 0; i < MaxInventoryGroups; i++ {
			var id [8]byte
			binary.LittleEndian.PutUint64(id[:], uint64(i))
			h := sha256.Sum256(id[:])
			r := Receipt{SHA256: hex.EncodeToString(h[:]), Logical: Span{Length: int64(i)}}
			if err := idx.whole(pass*8+i/65536, i%65536, &r, "verified", pass == 1, false); err != nil {
				t.Fatal(i, err)
			}
			if err := idx.label(fmt.Sprint(i), ""); err != nil {
				t.Fatal(i, err)
			}
		}
	}
	if err := idx.label("overflow", ""); !errors.Is(err, ErrBudget) {
		t.Fatal(err)
	}
	if err := idx.whole(16, 0, &Receipt{SHA256: strings.Repeat("0", 64)}, "verified", true, false); !errors.Is(err, ErrBudget) {
		t.Fatal(err)
	}
	sum := int64(MaxInventoryGroups) * (MaxInventoryGroups - 1) / 2
	p := InventoryPage{Totals: InventoryTotals{Whole: 2 * MaxInventoryGroups, WholeBytes: 2 * sum}}
	q := InventoryQuery{Limit: 1, Offset: MaxInventoryGroups - 1, DuplicatesOnly: true}
	if err := idx.page(t.Context(), q, &p); err != nil || p.Contents != MaxInventoryGroups || p.OriginalContents != p.Contents || p.ExtraCopies != p.Contents || p.DuplicateGroups != p.Contents || p.DistinctLabels != p.Contents || p.Conflicts != 0 || p.ExtraBytes != sum || p.ContentBytes != sum || p.Rows != p.Contents || p.Next != 0 || len(p.Items) != 1 || p.Items[0].Jobs != 2 || p.Items[0].Verified != 2 || p.Items[0].OriginalMatches != 1 {
		t.Fatal(err, p)
	}
	t.Logf("inventory capacity %d writes %d contents %d bytes %d labels", p.Totals.Whole, p.Contents, p.ContentBytes, p.DistinctLabels)
}

func FuzzInventoryGroups(fz *testing.F) {
	fz.Add([]byte{5, 14, 7, 34, 3, 4, 14, 230, 12, 14, 7}, uint8(2), true)
	fz.Fuzz(func(t *testing.T, data []byte, offset uint8, duplicates bool) {
		if len(data) > 256 {
			return
		}
		idx := newMemoryInventory()
		var keys []byte
		var counts [256]int
		var length int64
		for i, v := range data {
			if counts[v] == 0 {
				keys = append(keys, v)
				length += int64(v & 3)
			}
			counts[v]++
			r := Receipt{SHA256: fmt.Sprintf("%064x", v>>2), Logical: Span{Length: int64(v & 3)}}
			if err := idx.whole(i/3, i%3, &r, "structured", false, false); err != nil {
				t.Fatal(err)
			}
		}
		q := InventoryQuery{DuplicatesOnly: duplicates, Offset: int(offset), Limit: 5}
		var p InventoryPage
		p.Totals.Whole = len(data)
		for _, v := range data {
			p.Totals.WholeBytes += int64(v & 3)
		}
		if err := idx.page(t.Context(), q, &p); err != nil || p.ContentBytes != length || p.Contents != len(keys) {
			t.Fatal(err, p)
		}
		n, j := 0, 0
		for _, v := range keys {
			if duplicates && counts[v] == 1 {
				continue
			}
			if n >= q.Offset && j < 5 {
				if j >= len(p.Items) || p.Items[j].SHA256 != fmt.Sprintf("%064x", v>>2) || p.Items[j].Size != int64(v&3) || p.Items[j].Copies != counts[v] {
					t.Fatal(v, p)
				}
				j++
			}
			n++
		}
		next := 0
		if q.Offset+j < n {
			next = q.Offset + j
		}
		if j != len(p.Items) || n != p.Rows || p.Next != next {
			t.Fatal(n, j, p)
		}
	})
}
