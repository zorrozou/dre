package xfs

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

func clearedHistory(h []inode, count int) []inode {
	out := []inode{h[0]}
	for i := count - 1; i >= 0; i-- {
		repeated := h[1]
		repeated.lsn += uint64(i)
		out = append(out, repeated)
	}
	return append(out, h[2:]...)
}

func TestRetirementClears(t *testing.T) {
	now, h := sharedRetirementExample()
	now2, h2, names := retiredAliasesExample()
	for _, example := range [][]inode{h, h2} {
		for count := 0; count <= 6; count++ {
			input := clearedHistory(example, count)
			unmodified := slices.Clone(input)
			got, detail := retirementClears(input)
			if count < 1 || count > 4 {
				if got != nil || detail != "" {
					t.Fatal("unsupported count", count)
				}
				continue
			}
			if !reflect.DeepEqual(got, example) || (count > 1) != strings.Contains(detail, "checked empty forks") {
				t.Fatal("canonical history", count, detail)
			}
			if len(example) == 5 {
				if !sharedRetirementChain(now, got, 60) {
					t.Fatal("shared", count)
				}
			} else if !retirementPrefix(now2, got, 60) || !retiredAliasNames(got, names) {
				t.Fatal("names", count)
			}
			if !reflect.DeepEqual(input, unmodified) {
				t.Fatal("modified history")
			}
		}
	}
	for n := 0; n < 5; n++ {
		if got, _ := retirementClears(h[:n]); got != nil {
			t.Fatal("short history", n)
		}
	}
	for i := 1; i <= 4; i++ {
		for j, mutate := range []func(*inode){
			func(v *inode) { v.number++ }, func(v *inode) { v.gen++ }, func(v *inode) { v.birth++ },
			func(v *inode) { v.mode = directory }, func(v *inode) { v.format = local },
			func(v *inode) { v.links = 1 }, func(v *inode) { v.size = 4096 }, func(v *inode) { v.count = 1 },
			func(v *inode) { v.releaseMapped = false }, func(v *inode) { v.coreOnly = true },
			func(v *inode) { v.linkedCore = true }, func(v *inode) { v.realtime = true },
			func(v *inode) { v.body = []byte{1} }, func(v *inode) { v.attributeCount = 1 }, func(v *inode) { v.forkBlocks = 1 },
			func(v *inode) { v.lsn = 0 }, func(v *inode) { v.lsn = 50 }, func(v *inode) { v.lsn = 30 },
		} {
			for _, example := range [][]inode{h, h2} {
				input := clearedHistory(example, 4)
				mutate(&input[i])
				got, _ := retirementClears(input)
				if sharedRetirementChain(now, got, 60) || retirementPrefix(now2, got, 60) && retiredAliasNames(got, names) {
					t.Fatal("conflict", len(example), i, j)
				}
			}
		}
	}
}

func FuzzRetirementClears(f *testing.F) {
	for _, n := range []uint8{0, 1, 2, 3, 4, 5, 8} {
		f.Add(n, uint8(1), uint64(0), uint64(0), uint32(0), uint8(0))
	}
	f.Fuzz(func(t *testing.T, n, which uint8, order, blocks uint64, generation uint32, kind uint8) {
		now, h := sharedRetirementExample()
		count := int(n % 10)
		input := clearedHistory(h, count)
		if count != 0 {
			i := int(which)%count + 1
			v := &input[i]
			v.lsn ^= order
			v.gen ^= generation
			v.forkBlocks ^= blocks
			v.coreOnly = kind&1 != 0
			v.linkedCore = kind&2 != 0
			v.releaseMapped = kind&4 == 0
			v.attributeCount = uint32(kind >> 3)
		}
		got, _ := retirementClears(input)
		want := count >= 1 && count <= 4 && generation == 0 && blocks == 0 && kind == 0
		for j := 1; j <= count; j++ {
			want = want && input[j-1].lsn > input[j].lsn && input[j].lsn > input[j+1].lsn
		}
		if sharedRetirementChain(now, got, 60) != want {
			t.Fatal("inconsistent empty records", count, which, order)
		}
	})
}

func TestNoEmptyAfterUnlink(t *testing.T) {
	now, h := sharedRetirementExample()
	// Older linked data can be intentionally replaced by an empty
	// linked file or a sparse file, even in the same incarnation.
	for _, n := range []int64{0, 1, 4096} {
		latest := h[1]
		latest.size, latest.links = n, 1
		real := []inode{h[0], latest, h[3]}
		if got, ok := previous(now, real); !ok || got.lsn != latest.lsn || got.size != n {
			t.Fatal("valid linked change", n)
		}
		latest.lsn++
		for _, links := range []uint32{0, 1, 2} {
			latest.links = links
			for _, history := range [][]inode{{now, latest, h[2], h[3]}, {now, latest, h[1], h[2], h[3]}} {
				if _, ok := previous(now, history); ok {
					t.Fatal("post-unlink checkpoint", n, links)
				}
			}
		}
		latest.links = 1
		for _, mutate := range []func(*inode){
			func(v *inode) { v.birth++ }, func(v *inode) { v.number++ }, func(v *inode) { v.gen++ },
		} {
			other := h[2]
			mutate(&other)
			if _, ok := previous(now, []inode{now, latest, other}); !ok {
				t.Fatal("other identity", n)
			}
		}
	}
}
