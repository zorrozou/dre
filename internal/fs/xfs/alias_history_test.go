package xfs

import (
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"testing"
)

func TestAliasChange(t *testing.T) {
	row := entry{name: "former", number: 83, kind: 1}
	later := entry{name: "former", number: 84, kind: 1}
	old := inode{number: 83, mode: regular, gen: 7, birth: 1, links: 1, lsn: 10}
	gone := inode{number: 83, gen: 8, birth: 1, lsn: 40}
	cut := old
	cut.lsn, cut.links = 30, 0
	moved := old
	moved.lsn = 20
	other := old
	other.number, other.birth, other.lsn = 84, 2, 30
	absent := map[string]entry{}
	reassigned := map[string]entry{row.name: later}
	s := scanner{d: &disk{logHead: 50}, hist: map[uint64][]inode{83: {gone, cut, moved, old}, 84: {other}}}
	for _, test := range []struct {
		before, after uint64
		names         map[string]entry
		want          string
	}{
		{10, 20, absent, f.AliasRemoved}, {20, 30, absent, f.LastUnlink},
		{20, 30, reassigned, f.NameReassigned}, {20, 21, absent, ""}, {19, 20, nil, ""},
		{10, 20, reassigned, ""}, {11, 20, map[string]entry{row.name: row}, ""},
		{30, 40, absent, ""}, {0, 30, absent, ""}, {20, 20, absent, ""},
	} {
		x := s.endedAlias(row, test.names, test.before, test.after)
		if x.Kind != test.want || x.Kind != "" && (x.Timeline != "xlog" || x.Observed != test.before || x.Changed != test.after) {
			t.Fatalf("test %+v: %+v", test, x)
		}
	}
	for i, change := range []func([]inode){
		func(v []inode) { v[0].gen++ }, func(v []inode) { v[1].birth++ },
		func(v []inode) { v[2].number++ }, func(v []inode) { v[2].lsn = 30 },
		func(v []inode) { v[2].links = 0; v[1].links = 1 }, func(v []inode) { v[3].gen = 0 },
		func(v []inode) { v[0].lsn = 50 }, func(v []inode) { v[2].mode = directory },
	} {
		h := []inode{gone, cut, moved, old}
		change(h)
		s.hist[83] = h
		if x := s.endedAlias(row, reassigned, 10, 30); x.Kind != "" {
			t.Fatalf("conflict %d: %+v", i, x)
		}
	}
	s.hist[83] = []inode{gone, cut, moved, old}
	s.hist[84] = []inode{other, other}
	if s.endedAlias(row, reassigned, 20, 30).Kind != "" {
		t.Fatal("duplicate replacement")
	}
	s.hist[83] = []inode{gone, old}
	if s.endedAlias(row, absent, 10, 40).Kind != f.LastUnlink {
		t.Fatal("retired in one transaction")
	}
}
