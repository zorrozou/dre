package dre

import (
	"context"
	"encoding/hex"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func entryExample(page int, obj, kind, s string) DirectoryEntry {
	return DirectoryEntry{Page: page, Object: obj, Kind: kind, Display: s, NameHex: hex.EncodeToString([]byte(s)), Target: "deleted", Evidence: "row"}
}

func TestDirectoryEntryTrace(t *testing.T) {
	r := Report{Directories: &DirectoryReport{}}
	d := r.Directories
	add := func(id, parent string) {
		d.Pages = append(d.Pages, DirectoryPage{Owner: id, Parent: parent, State: "active", Generation: "1"})
	}
	add("1", "1")
	add("2", "1")
	add("3", "2")
	add("4", "3")
	add("5", "6")
	add("6", "5")
	add("7", "9")
	add("8", "")
	add("10", "")
	add("10", "1")
	file := func(p int) DirectoryEntry { return entryExample(p, "90", "file", "item") }
	d.Entries = []DirectoryEntry{entryExample(0, "2", "directory", "old"), entryExample(0, "2", "directory", "new"),
		entryExample(1, "3", "directory", "child"), file(2), file(2), file(4), file(6), file(7), file(8), file(0)}
	d.Entries[4].Evidence = "slack"
	verify := func(index int, chain, stop, id string, n int) DirectoryEntryDetail {
		t.Helper()
		item, err := explainDirectoryEntry(t.Context(), r, index)
		if err != nil || item.Chain != chain || item.Stop != stop || item.StopObject != id || len(item.Ancestors) != n || !item.DiagnosticOnly || item.EntryRef != index || !reflect.DeepEqual(item.Entry, d.Entries[index]) {
			t.Fatal(index, item, err)
		}
		return item
	}
	a := verify(4, "detached", "conflict", "2", 2)
	if a.Observations != 2 || a.Entry.Evidence != "slack" || a.DisplayPath != "[directory-2]/child/item" || a.Ancestors[0].Name == nil || a.Ancestors[0].Name.EntryRef != 2 || a.Ancestors[1].Name != nil || a.Ancestors[1].ParentPage != nil {
		t.Fatal(a)
	}
	verify(0, "rooted", "root", "", 1)
	verify(5, "detached", "cycle", "5", 2)
	verify(6, "detached", "missing-owner", "9", 1)
	verify(7, "detached", "missing-parent", "", 1)
	b := verify(8, "gapped", "root", "", 2)
	if b.Ancestors[0].ParentPage == nil || *b.Ancestors[0].ParentPage != 9 || b.Ancestors[0].Name != nil || *b.Ancestors[1].ParentPage != 0 {
		t.Fatal(b)
	}
	verify(9, "rooted", "root", "", 1)
	d.Entries[1] = d.Entries[0]
	c := verify(3, "rooted", "root", "", 3)
	if c.DisplayPath != "old/child/item" || c.Ancestors[1].Name.EntryRef != 0 || c.Ancestors[1].Name.Observations != 2 {
		t.Fatal(c)
	}
	d.Entries[9].Display = "bad"
	if got, err := explainDirectoryEntry(t.Context(), r, 0); !errors.Is(err, ErrCorrupt) || !reflect.DeepEqual(got, DirectoryEntryDetail{}) {
		t.Fatal(got, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	id := strings.Repeat("b", 64)
	if _, err := QueryDirectoryEntry(ctx, "", id, id, 0); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for _, n := range []int{-1, 32768} {
		if _, err := QueryDirectoryEntry(t.Context(), "", id, id, n); !errors.Is(err, ErrRange) {
			t.Fatal(err)
		}
	}
	if _, err := QueryDirectoryEntry(t.Context(), "", id, "", 0); !errors.Is(err, ErrRange) {
		t.Fatal(err)
	}
}

func TestDirectoryEntryLimits(t *testing.T) {
	for _, wide := range []bool{false, true} {
		d := &DirectoryReport{}
		for i := range 130 {
			d.Pages = append(d.Pages, DirectoryPage{Owner: strconv.Itoa(i), Parent: strconv.Itoa(max(0, i-1)), State: "active"})
			if wide && i > 0 {
				d.Entries = append(d.Entries, entryExample(i-1, strconv.Itoa(i), "directory", strings.Repeat("a", 255)))
			}
		}
		index := len(d.Entries)
		d.Entries = append(d.Entries, entryExample(129, "200", "file", "item"))
		a, err := explainDirectoryEntry(t.Context(), Report{Directories: d}, index)
		if err != nil || a.Chain != "detached" || len(a.DisplayPath) > 4096 {
			t.Fatal(err, a)
		}
		if wide {
			if a.Stop != "length" || a.StopObject != "114" || len(a.Ancestors) != 15 {
				t.Fatal(a.Stop, a.StopObject, len(a.Ancestors))
			}
		} else if a.Stop != "depth" || a.StopObject != "1" || len(a.Ancestors) != 128 {
			t.Fatal(a.Stop, a.StopObject, len(a.Ancestors))
		}
	}
}

func FuzzDirectoryEntry(f *testing.F) {
	f.Add([]byte{0, 1, 2, 3}, uint8(3))
	f.Add([]byte{2, 1, 1}, uint8(2))
	f.Fuzz(func(t *testing.T, links []byte, index uint8) {
		if len(links) > 32 {
			return
		}
		d := &DirectoryReport{Pages: []DirectoryPage{{Owner: "0", Parent: "0", State: "active"}}}
		for i, v := range links {
			d.Pages = append(d.Pages, DirectoryPage{Owner: strconv.Itoa(i + 1), Parent: strconv.Itoa(int(v) % (len(links) + 2)), State: "released"})
		}
		start := int(index) % len(d.Pages)
		d.Entries = []DirectoryEntry{entryExample(start, "100", "file", "name")}
		got, err := explainDirectoryEntry(t.Context(), Report{Directories: d}, 0)
		if err != nil {
			t.Fatal(err)
		}
		seen := map[int]bool{}
		n, name, stop, chain := 0, "name", "root", "rooted"
		for i := start; ; {
			if i > len(links) {
				stop, chain = "missing-owner", "detached"
				break
			}
			if seen[i] {
				stop, chain = "cycle", "detached"
				break
			}
			if n >= len(got.Ancestors) || got.Ancestors[n].Object != strconv.Itoa(i) || got.Ancestors[n].Name != nil {
				t.Fatal(got)
			}
			n++
			if i == 0 {
				break
			}
			name = "[directory-" + strconv.Itoa(i) + "]/" + name
			chain = "gapped"
			seen[i] = true
			i = int(links[i-1]) % (len(links) + 2)
		}
		if got.DisplayPath != name || got.Chain != chain || got.Stop != stop || len(got.Ancestors) != n {
			t.Fatal(got, n, name, chain, stop)
		}
	})
}
