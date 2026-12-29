package xfs

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/zorrozou/dre/pkg/history"
)

func TestAliasBlockVersion(t *testing.T) {
	ctx := context.Background()
	d, h, a, z := dirImage()
	d.ags, d.agbits, d.agblocks = 1, 8, 256
	const tick uint64 = 1<<32 + 24
	d.logHead, d.cleanEndpoint = tick+100, true
	old := inode{mode: directory, number: 224, links: 2, birth: 15, gen: 6, lsn: tick, format: extents, size: 512, count: 1, body: rtHistoryExtent(0, 100, 1, false)}
	after := old
	after.lsn += 10
	after.format, after.size, after.count, after.body = local, 6, 0, []byte{0, 0, 0, 0, 0, 128}
	s := scanner{d: d, hist: map[uint64][]inode{224: {after, old}}}
	image := logRecord{lsn: tick, buffers: [][][]byte{{h, a, z}}}
	if e := d.rememberDirectories(ctx, image); e != nil {
		t.Fatal(e)
	}
	want := []entry{{number: 309, name: "a", kind: 1}}
	check := func(old inode, parent uint64, expect []entry) {
		t.Helper()
		rows, err := s.pastEntries(ctx, old, parent)
		if err != nil || (rows == nil) != (expect == nil) || !slices.Equal(rows, expect) {
			t.Fatal(rows, err, expect)
		}
	}
	check(old, 128, want)
	check(old, 127, nil)
	check(after, 128, []entry{})
	rows, err := s.pastEntries(ctx, after, 128)
	if err != nil || s.followingNames(old, after, rows) == nil || s.followingNames(old, after, nil) != nil {
		t.Fatal("unknown or empty", err)
	}
	for i, change := range []func(*inode){
		func(v *inode) { v.lsn-- }, func(v *inode) { v.size++ },
		func(v *inode) { v.gen = 0 }, func(v *inode) { v.birth = 0 },
		func(v *inode) { v.body = rtHistoryExtent(0, 99, 1, false) },
		func(v *inode) { v.body = rtHistoryExtent(0, 100, 1, true) },
		func(v *inode) { v.body = rtHistoryExtent(1, 100, 1, false) },
		func(v *inode) { v.realtime = true }, func(v *inode) { v.count = 2 },
		func(v *inode) { v.links = 0 }, func(v *inode) { v.mode = regular },
	} {
		bad := old
		change(&bad)
		s.hist[224][1] = bad
		if got, err := s.pastEntries(ctx, bad, 128); err != nil || got != nil {
			t.Fatalf("case %d %v %v", i, got, err)
		}
		s.hist[224][1] = old
	}
	s.hist[224] = append(s.hist[224], old)
	check(old, 128, nil)
	s.hist[224] = s.hist[224][:2]
	for _, flag := range []*bool{&d.v4, &d.external, &d.secondary, &d.cleanEndpoint} {
		*flag = !*flag
		check(old, 128, nil)
		*flag = !*flag
	}
	d.activeTail = tick - 1
	check(old, 128, nil)
	d.activeTail = 0
	c, cancel := context.WithCancel(ctx)
	cancel()
	if _, e := s.pastEntries(c, old, 128); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	k := dirVersion{tick, 51200}
	saved := d.dirPages[k]
	for _, stamp := range []history.Stamp{{Timeline: "xlog/lab", Order: tick + 1}, {Timeline: "xlog/other", Order: tick}} {
		b, e := journalPage(ctx, stamp, h, [][]byte{a, z})
		if e != nil {
			t.Fatal(e)
		}
		d.dirPages[k] = b
		check(old, 128, nil)
	}
	d.dirPages[k] = saved
	check(old, 128, want)
	if e := d.rememberDirectories(ctx, image); e != nil {
		t.Fatal(e)
	}
	check(old, 128, nil)
}
