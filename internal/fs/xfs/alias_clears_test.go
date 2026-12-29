package xfs

import (
	"reflect"
	"slices"
	"testing"
)

func TestEmptyRetirementHistoryBounds(t *testing.T) {
	now := inode{number: 132, gen: 8, birth: 81, format: extents, lsn: 200}
	sequence := func(extra, tail int) []inode {
		h := []inode{now}
		clear := now
		clear.mode = regular
		clear.gen--
		clear.releaseMapped = true
		for j := extra; j >= 0; j-- {
			clear.lsn = 100 + uint64(j)
			h = append(h, clear)
		}
		for j := 0; j < tail; j++ {
			v := clear
			v.lsn = 99 - uint64(j)
			v.size, v.count, v.forkBlocks = 500, 1, 1
			if j > 0 {
				v.links = 1
			}
			v.body = make([]byte, 16)
			h = append(h, v)
		}
		return h
	}
	reject := func(h []inode) {
		t.Helper()
		result, repeats := aliasClears(now, h)
		if len(repeats) != 0 || !reflect.DeepEqual(result, h) {
			t.Fatalf("collapsed an inconsistent history of %d records", len(h))
		}
	}
	for _, extra := range []int{1, 2, 3} {
		for tail := 2; tail <= 10; tail++ {
			h := sequence(extra, tail)
			want := sequence(0, tail)
			saved := slices.Clone(h)
			out, repeats := aliasClears(now, h)
			if !reflect.DeepEqual(out, want) || !reflect.DeepEqual(h, saved) || !reflect.DeepEqual(repeats, h[1:1+extra]) {
				t.Fatalf("incorrect normalization %d/%d", extra, tail)
			}
			out[1].lsn++
			if !reflect.DeepEqual(h, saved) {
				t.Fatal("shared normalized slice")
			}
			for i := 1; i <= extra+1; i++ {
				for j, mutate := range []func(*inode){
					func(v *inode) { v.number++ }, func(v *inode) { v.birth++ }, func(v *inode) { v.gen++ },
					func(v *inode) { v.links++ }, func(v *inode) { v.format = local }, func(v *inode) { v.realtime = true },
					func(v *inode) { v.mode = directory }, func(v *inode) { v.releaseMapped = false }, func(v *inode) { v.coreOnly = true },
					func(v *inode) { v.count++ }, func(v *inode) { v.forkBlocks++ }, func(v *inode) { v.attributeCount++ },
					func(v *inode) { v.attr = &attributeFork{} }, func(v *inode) { v.body = []byte{1} }, func(v *inode) { v.lsn = 0 },
					func(v *inode) { v.lsn = h[i-1].lsn }, func(v *inode) { v.gen = 0 },
				} {
					conflict := slices.Clone(h)
					mutate(&conflict[i])
					if _, repeats := aliasClears(now, conflict); len(repeats) > 0 {
						t.Fatal("invalid record normalized", i, j)
					}
					reject(conflict)
				}
			}
			// A data-bearing intermediate image may never disappear, even when
			// other records on both sides are empty.
			for i := 1; i <= extra+1; i++ {
				conflict := slices.Clone(h)
				conflict[i].size = 1
				kept, _ := aliasClears(now, conflict)
				if !slices.ContainsFunc(kept, func(v inode) bool { return v.size == 1 && v.lsn == conflict[i].lsn }) {
					t.Fatal("lost an intermediate version")
				}
			}
		}
	}
	for _, h := range [][]inode{sequence(0, 4), sequence(4, 4), sequence(1, 1), sequence(1, 11), sequence(3, 11)} {
		reject(h)
	}
}
