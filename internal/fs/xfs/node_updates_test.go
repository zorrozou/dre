package xfs

import (
	"context"
	"errors"
	"strings"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/names"
)

const updateBase uint64 = 1<<32 | 8

func updateSample(t *testing.T, mode string) (*scanner, inode) {
	t.Helper()
	d, in, pages := tinyNode()
	d.root = 128
	d.logHead = updateBase + 40
	d.cleanEndpoint = true
	in.lsn = updateBase
	in.gen = 3
	in.birth = 5
	after := in
	after.lsn += 10
	short := in
	short.lsn -= 2
	short.format = local
	short.body = nil
	short.count = 0
	add := func(at uint64, items []loggedTestPage) {
		r := logRecord{lsn: at}
		for _, p := range items {
			r.buffers = append(r.buffers, p.regions)
		}
		d.recordNodeWrites(r)
		if e := d.rememberDirectories(context.Background(), r); e != nil {
			t.Fatal(e)
		}
	}
	// Reuse unchanged index root, free-space information and right leaf.
	// "a" -> "b" changes only one data page and one hash leaf.
	_, _, latest := tinyNode()
	latest[0].regions[1][105] = 'b'
	be.PutUint32(latest[2].regions[1][72:], 98)
	be.PutUint32(latest[1].regions[1][64:], 98)
	// Keep the first leaf high key constant by placing a stale slot last.
	for _, set := range [][]loggedTestPage{pages, latest} {
		be.PutUint32(set[1].regions[1][64:], 99)
		leaf := set[2].regions[1]
		be.PutUint16(leaf[56:], 3)
		be.PutUint16(leaf[58:], 1)
		be.PutUint32(leaf[80:], 99)
	}
	now := []loggedTestPage{latest[0], latest[2]}
	switch mode {
	case "only data":
		now = now[:1]
	case "only index":
		now = now[1:]
	case "neither":
		now = []loggedTestPage{latest[4]}
	case "duplicate":
		now = append(now, now[1])
	case "cancel":
		le.PutUint16(latest[2].regions[0][4:], dirLeafNType<<11|2)
	case "unsupported":
		le.PutUint16(latest[2].regions[0][4:], 7<<11)
	case "wrong owner":
		latest[2].regions[1][55] ^= 1
	case "short item":
		latest[0].regions = latest[0].regions[:2]
		now[0] = latest[0]
	case "no root":
		pages = append(pages[:1], pages[2:]...)
	case "stale frame":
		after.gen++
	case "new parent":
		after.birth++
	case "bad base":
		pages[1].regions[1][67] ^= 1
	case "partial overlap":
		le.PutUint16(latest[2].regions[0][6:], 2)
	}
	add(after.lsn, now)
	if mode == "intervening" {
		add(after.lsn-1, []loggedTestPage{latest[4]})
	}
	add(in.lsn, pages)
	d.nodeLog.complete = mode != "chain gap"
	linked := inode{number: 309, birth: 2, gen: 9, mode: regular, links: 1, lsn: in.lsn}
	retired := inode{number: 309, birth: 2, gen: 10, lsn: after.lsn + 4}
	if mode == "slot reused" {
		retired.birth++
	}
	if mode == "child generation" {
		retired.gen++
	}
	if mode == "already gone" {
		retired.lsn = after.lsn
	}
	if mode == "unlinked" {
		linked.links = 0
	}
	s := &scanner{d: d, hist: map[uint64][]inode{224: {after, in, short}, 309: {retired, linked}}}
	if mode == "duplicate base stamp" {
		short.lsn = in.lsn
		s.hist[224] = []inode{after, in, short}
	}
	return s, after
}

func TestNodeChanges(t *testing.T) {
	for _, mode := range []string{"valid", "only data", "only index", "neither", "duplicate", "cancel", "unsupported", "wrong owner", "short item", "no root", "stale frame", "new parent", "bad base", "partial overlap", "intervening", "chain gap", "slot reused", "child generation", "already gone", "unlinked", "duplicate base stamp"} {
		t.Run(mode, func(t *testing.T) {
			s, in := updateSample(t, mode)
			e := s.collectNodeUpdates(context.Background(), in, 128, names.Path{})
			if e != nil && !isolated(e) {
				t.Fatal(e)
			}
			hints := s.leafHints[309]
			if mode == "valid" {
				if e != nil || len(hints) != 1 || hints[0].Proven || hints[0].Path != "b" || !strings.Contains(hints[0].Reason, "base 0000000100000008") {
					t.Fatalf("%v %v", e, hints)
				}
			} else if len(hints) != 0 {
				t.Fatal(hints)
			}
		})
	}
}

func TestNodeChangeBudgets(t *testing.T) {
	s, in := updateSample(t, "valid")
	s.nodeWork = 4 << 20
	if e := s.collectNodeUpdates(context.Background(), in, 128, names.Path{}); !errors.Is(e, f.ErrBudget) || len(s.leafHints) != 0 {
		t.Fatal(e)
	}
	s, in = updateSample(t, "valid")
	c, cancel := context.WithCancel(context.Background())
	cancel()
	if e := s.collectNodeUpdates(c, in, 128, names.Path{}); !errors.Is(e, context.Canceled) || len(s.leafHints) != 0 {
		t.Fatal(e)
	}
	d, _, pages := tinyNode()
	d.nodeLog.writes = make([]nodeWrite, maxNodeWrites)
	d.nodeLog.writes[maxNodeWrites-1].at = updateBase
	d.recordNodeWrites(logRecord{lsn: updateBase, buffers: [][][]byte{pages[0].regions}})
	if !d.nodeLog.invalid || !d.nodeLog.limited || len(d.nodeLog.writes) != 0 {
		t.Fatal("write cap")
	}
	d, _, _ = tinyNode()
	d.recordNodeWrites(logRecord{lsn: updateBase, buffers: [][][]byte{nil}})
	if !d.nodeLog.invalid {
		t.Fatal("unknown span")
	}
}

func FuzzNodeCommit(fz *testing.F) {
	fz.Add([]byte{})
	fz.Add([]byte{0, 0, 0})
	fz.Add([]byte{1, 2, 3, 5, 10, 7})
	fz.Fuzz(func(t *testing.T, edits []byte) {
		s, in := updateSample(t, "valid")
		w := s.d.nodeLog.writes
		for i := 0; i+2 < min(128, len(edits)); i += 3 {
			r := &w[int(edits[i])%len(w)]
			n := int64(int8(edits[i+2]))
			switch edits[i+1] % 4 {
			case 0:
				r.kind ^= uint16(edits[i+2]) << 8
			case 1:
				r.span.Offset += n
			case 2:
				r.span.Length += n
			case 3:
				r.at += uint64(n)
			}
		}
		_ = s.collectNodeUpdates(context.Background(), in, 128, names.Path{})
		for _, h := range s.leafHints[309] {
			if h.Proven || h.Path != "b" {
				t.Fatal(h)
			}
		}
	})
}
