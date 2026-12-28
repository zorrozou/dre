package ext4

import (
	"bytes"
	"context"
	"errors"
	"math"
	"testing"

	"github.com/zorrozou/dre/internal/fs/ext4/jbd2"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestTablePages(t *testing.T) {
	// Newest first across a sequence wrap. Older duplicates cannot poison a
	// later write, and an intervening revoke cannot uncover a stale page.
	idx := jbd2.Index{Transactions: []jbd2.Transaction{
		{Sequence: 0, Revoked: []uint64{9, 10, 13, 15}, Blocks: []jbd2.Reference{
			{Target: 11, LogBlock: 42, Escaped: true}, {Target: 12, LogBlock: 43},
			{Target: 12, LogBlock: 44}, {Target: 13, LogBlock: 45}, {Target: 15, LogBlock: 46},
		}},
		{Sequence: math.MaxUint32, Revoked: []uint64{11}, Blocks: []jbd2.Reference{
			{Target: 10, LogBlock: 12}, {Target: 11, LogBlock: 13}, {Target: 11, LogBlock: 14}, {Target: 14, LogBlock: 15},
		}},
	}}
	m := tablePages(idx, 10, 5)
	if len(m) != 5 || !m[10].revoked || m[10].duplicate || m[11].revoked || m[11].duplicate || !m[11].ref.Escaped || m[11].ref.LogBlock != 42 || !m[12].duplicate || !m[13].revoked || !m[13].duplicate || m[14].sequence != math.MaxUint32 {
		t.Fatal(m)
	}
	if len(tablePages(idx, 10, 0)) != 0 || len(tablePages(idx, math.MaxUint64, 5)) != 0 {
		t.Fatal("target range overflow")
	}
}

func testTableGeometry() geometry {
	return geometry{block: 1024, first: 1, blocks: 97, bpg: 32, ipg: 16, inodeSize: 128, descSize: 64, groups: 3,
		metadata: true, journalInode: 8, tablesBackup: &tableGeometry{reserved: 1, slots: map[int64]bool{0: true, 1: true, 2: true}, copies: []int64{1, 2}}}
}

func TestTableRanges(t *testing.T) {
	d := &disk{geometry: testTableGeometry(), cache: make(map[int64][]byte), reservedBlocks: make(map[int64]bool)}
	rows := []group{{blockMap: 4, inodeMap: 7, table: 10}, {blockMap: 5, inodeMap: 8, table: 12}, {blockMap: 6, inodeMap: 9, table: 95}}
	if !d.tableRanges(rows) {
		t.Fatal("disjoint flex group")
	}
	d.installGroups(rows)
	for i := int64(0); i < d.blocks; i++ {
		want := i <= 13 || (i >= 33 && i <= 35) || (i >= 65 && i <= 67) || i >= 95
		if d.metadataBlock(i) != want {
			t.Fatal(i, want)
		}
	}
	for _, i := range []int64{-1, 0, 1, 2, 3, 6, 9, 11, 13, 32, 33, 35, 64, 65, 67, 96, 97, math.MaxInt64} {
		rows[2].table = i
		if d.tableRanges(rows) {
			t.Fatal("overlap or escape", i)
		}
	}
	rows[2].table = 95
	d.tablesBackup.reserved = 31
	if d.tableRanges(rows) {
		t.Fatal("table larger than group")
	}
}

func TestJournalLocatorIsolation(t *testing.T) {
	d := &disk{geometry: testTableGeometry(), locatingJournal: true}
	m := mapper{d: d, in: inode{num: 8, size: 1024, flags: extentFlag}}
	allowed := func(want bool) {
		t.Helper()
		got, e := m.available(14)
		if got != want || want && e != nil || !want && !errors.Is(e, f.ErrCorrupt) {
			t.Fatal(got, e)
		}
	}
	allowed(true)
	if ok, e := m.available(35); ok || e != nil {
		t.Fatal("reserved block", ok, e)
	}
	for _, bad := range []inode{
		{num: 9, flags: extentFlag}, {num: 8, flags: extentFlag, deleted: true},
		{num: 8, flags: extentFlag, dtime: 1}, {num: 8}, {num: 8, flags: extentFlag, size: 131072*1024 + 1},
	} {
		m.in = bad
		allowed(false)
	}
	m.in = inode{num: 8, size: 1024, flags: extentFlag}
	d.metadata = false
	allowed(false)
	d.metadata = true
	d.tablesBackup = nil
	allowed(false)
}

func TestTableRowsBounded(t *testing.T) {
	d := &disk{geometry: testTableGeometry()}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := d.tableRows(ctx, 0, nil); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	for _, i := range []int64{-1, 3} {
		if why, e := d.tableRows(t.Context(), i, nil); e != nil || why == "" {
			t.Fatal(i, why, e)
		}
	}
	for _, w := range []int64{32, 64} {
		d.descSize = w
		data := make([]byte, 4096)
		v, e := f.ReaderView("disk", "1", bytes.NewReader(data), 4096, nil)
		if e != nil {
			t.Fatal(e)
		}
		d.member = f.Member{ID: "disk", Size: 4096, View: v}
		rows := make([]tableRow, d.groups)
		for i := range rows {
			rows[i].primary.invalid = true
		}
		if why, e := d.tableRows(t.Context(), 0, rows); e != nil || why != "" {
			t.Fatal(why, e)
		}
		for _, r := range rows {
			if !r.primary.invalid || r.checked != 0 {
				t.Fatal("empty slot")
			}
		}
	}
}

func FuzzExt4GroupDescriptors(fz *testing.F) {
	fz.Add(uint32(17), false, []byte{4, 0, 0, 0, 7, 0, 0, 0, 10})
	fz.Add(uint32(math.MaxUint32), true, []byte{5, 0, 0, 0, 8, 0, 0, 0, 12})
	fz.Fuzz(func(t *testing.T, seed uint32, narrow bool, data []byte) {
		g := testTableGeometry()
		if narrow {
			g.descSize = 32
		}
		g.seed = seed
		i := int64(seed) % g.groups
		b := make([]byte, g.descSize)
		copy(b, data)
		clear(b[30:32])
		le.PutUint16(b[30:], uint16(rawCRC(numbered(g.seed, uint32(i)), b)))
		saved := bytes.Clone(b)
		r, checked := g.descriptor(i, b)
		if !checked || !bytes.Equal(b, saved) {
			t.Fatal("not checked or mutated")
		}
		if !r.invalid && (r.blockMap < 1 || r.inodeMap < 1 || r.blockMap == r.inodeMap || r.blockMap >= g.blocks || r.inodeMap >= g.blocks || r.table < 1 || r.table > g.blocks-2) {
			t.Fatal("out of range", r)
		}
		b[30] ^= 1
		if r, ok := g.descriptor(i, b); ok || !r.invalid {
			t.Fatal("corrupt accepted")
		}
		if r, ok := g.descriptor(i, b[:len(b)-1]); ok || !r.invalid {
			t.Fatal("short accepted")
		}
	})
}
