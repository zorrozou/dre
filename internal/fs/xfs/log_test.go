package xfs

import (
	"context"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestLabHistory(t *testing.T) {
	d := lab(t)
	ctx := context.Background()
	h, e := d.history(ctx)
	if e != nil {
		t.Fatal(e)
	}
	var count int
	for no, versions := range h {
		now, e := d.inodeAt(ctx, no)
		if e != nil {
			t.Fatal(e)
		}
		old, ok := previous(now, versions)
		if !ok {
			continue
		}
		count++
		runs, e := d.mapping(ctx, old, true)
		if e != nil {
			t.Fatal(e)
		}
		t.Log(no, old.size, runs)
		if old.size == 3<<20 && (len(runs) != 3 || runs[0].Length != 1<<20 || runs[1].State != f.Missing || runs[2].Length != 1<<20) {
			t.Fatal("shared middle was not isolated")
		}
	}
	if count == 0 {
		t.Fatal("no historical results")
	}
}
func TestInactivationBeforeRetirement(t *testing.T) {
	now := inode{number: 133, gen: 9, birth: 1, lsn: 33}
	truncated := inode{number: 133, gen: 8, birth: 1, lsn: 30, mode: regular, format: extents}
	linked := truncated
	linked.size, linked.count, linked.links, linked.lsn, linked.body = 12<<20, 1, 1, 26, make([]byte, 16)
	if old, ok := previous(now, []inode{now, truncated, linked}); !ok || old.lsn != 26 || old.size != 12<<20 {
		t.Fatal(old, ok)
	}
	for _, mutate := range []func(*inode){
		func(i *inode) { i.gen-- }, func(i *inode) { i.birth++ }, func(i *inode) { i.lsn = 30 },
		func(i *inode) { i.links = 0 }, func(i *inode) { i.number++ }, func(i *inode) { i.body = nil },
		func(i *inode) { i.count = 0 }, func(i *inode) { i.format = 0 },
	} {
		bad := linked
		mutate(&bad)
		if _, ok := previous(now, []inode{now, truncated, bad}); ok {
			t.Fatal("accepted", bad)
		}
	}
}

func TestStaleIncarnation(t *testing.T) {
	now := inode{gen: 9, birth: 1, lsn: 12}
	item := inode{gen: 8, birth: 1, lsn: 10, mode: regular, format: extents, links: 1}
	if _, ok := previous(now, []inode{now, item}); !ok {
		t.Fatal("no predecessor")
	}
	for _, mut := range []string{"gen", "lsn", "birth", "mode"} {
		bad := now
		switch mut {
		case "gen":
			bad.gen++
		case "lsn":
			bad.lsn++
		case "birth":
			bad.birth++
		case "mode":
			bad.mode = regular
		}
		if _, ok := previous(bad, []inode{now, item}); ok {
			t.Fatal(mut)
		}
	}
}
