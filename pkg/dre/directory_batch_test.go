package dre

import (
	"context"
	"errors"
	"reflect"
	"strconv"
	"testing"
)

func checkDirectoryBatch(t *testing.T, r Report, refs []int) DirectoryEntryBatch {
	t.Helper()
	b, err := directoryBatch(t.Context(), r, "test", refs)
	if err != nil || b.Snapshot != "test" || len(b.Items) != len(refs) || !b.DiagnosticOnly {
		t.Fatal(err, b)
	}
	pages := map[int]DirectoryWitness{}
	for _, p := range b.Pages {
		if _, ok := pages[p.PageRef]; ok {
			t.Fatal("duplicate page")
		}
		pages[p.PageRef] = p.DirectoryWitness
	}
	for i, x := range b.Items {
		y, e := explainDirectoryEntry(t.Context(), r, refs[i])
		if e != nil {
			t.Fatal(e)
		}
		p, ok := pages[x.Entry.Page]
		if !ok || !reflect.DeepEqual(p, y.Page) || x.EntryRef != refs[i] || !reflect.DeepEqual(x.Entry, y.Entry) ||
			x.DisplayPath != y.DisplayPath || x.Observations != y.Observations || x.StopObject != y.StopObject || x.Stop != y.Stop ||
			x.Chain != y.Chain || len(x.AncestorIndexes) != len(y.Ancestors) {
			t.Fatal(x, y)
		}
		for j, n := range x.AncestorIndexes {
			if !reflect.DeepEqual(b.Ancestors[n], y.Ancestors[j]) {
				t.Fatal(n, x, y)
			}
		}
	}
	return b
}

func TestDirectoryBatch(t *testing.T) {
	d := &DirectoryReport{Pages: []DirectoryPage{{Owner: "1", Parent: "1", State: "active"}, {Owner: "1", State: "active"}, {Owner: "2", Parent: "1", State: "released"}}}
	r := Report{Directories: d}
	refs := make([]int, MaxDirectoryEntries)
	for i := range refs {
		e := entryExample(i%2, "3", "file", "x")
		e.Offset = int64(i)
		if i%2 == 1 {
			e.Evidence = "slack"
		}
		d.Entries = append(d.Entries, e)
		refs[i] = len(refs) - 1 - i
	}
	a := checkDirectoryBatch(t, r, refs)
	if len(a.Ancestors) != 1 || len(a.Pages) != 2 || a.Pages[0].PageRef != 1 || a.Items[0].Observations != 64 {
		t.Fatal(a)
	}
	d.Entries[5] = entryExample(0, "2", "directory", "left")
	d.Entries[7] = entryExample(0, "2", "directory", "right")
	d.Entries[8] = entryExample(2, "3", "file", "x")
	b := checkDirectoryBatch(t, r, []int{8, 5, 6, 0, 7})
	if b.Items[0].Stop != "conflict" || len(b.Ancestors) != 2 {
		t.Fatal(b)
	}
	for _, v := range [][]int{nil, {}, {-1}, {0, 0}, {3, 64}, {0, 32768}, append(refs, 64)} {
		batch, err := directoryBatch(t.Context(), r, "test", v)
		if !errors.Is(err, ErrRange) || !reflect.DeepEqual(batch, DirectoryEntryBatch{}) {
			t.Fatal(v, batch, err)
		}
	}
	// Check rows outside the selection as well.
	d.Entries[63].Display = "wrong"
	if z, err := directoryBatch(t.Context(), r, "test", []int{0, 1}); !errors.Is(err, ErrCorrupt) || !reflect.DeepEqual(z, DirectoryEntryBatch{}) {
		t.Fatal(z, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := QueryDirectoryEntries(ctx, "", "", "", nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func FuzzDirectoryBatch(f *testing.F) {
	f.Add([]byte{0, 0, 1, 2, 0, 1})
	f.Add([]byte{1, 5, 1, 3, 7, 9, 5, 11})
	f.Fuzz(func(t *testing.T, values []byte) {
		if len(values) == 0 || len(values) > 12 {
			return
		}
		d := &DirectoryReport{Pages: []DirectoryPage{{Owner: "0", Parent: "0", State: "active"}}}
		var refs []int
		for i, b := range values {
			id := strconv.Itoa(i + 1)
			parent := (int(b) >> 3) % (len(values) + 2)
			d.Pages = append(d.Pages, DirectoryPage{Owner: id, Parent: strconv.Itoa(parent), State: "released"})
			e := entryExample(int(b)%(i+2), "123", "file", strconv.Itoa(int(b)%3))
			if b&1 == 1 {
				e.Evidence = "slack"
			}
			e.Offset = int64(i)
			d.Entries = append(d.Entries, e)
			if i == 0 || b&2 != 0 {
				refs = append(refs, i)
			}
		}
		checkDirectoryBatch(t, Report{Directories: d}, refs)
	})
}
