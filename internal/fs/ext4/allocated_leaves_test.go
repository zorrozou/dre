package ext4

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/zorrozou/dre/internal/fs/ext4/jbd2"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

func allocatedFixture(t *testing.T) (*scanner, *history, []byte) {
	t.Helper()
	const page = 8
	const block = 4096
	data := bytes.Repeat([]byte{42}, block)
	view, e := f.ReaderView("data", "1", bytes.NewReader(data), block, nil)
	if e != nil {
		t.Fatal(e)
	}
	ref := jbd2.Reference{Target: page, LogBlock: 0}
	owner := &disk{geometry: geometry{id: "v", blocks: 64, block: block}, member: f.Member{ID: "data", Role: "data", Version: "1", Size: block, View: view}}
	s := &scanner{d: owner, scanAllocated: true}
	h := &history{view: view, mapping: []f.Run{{Span: f.Span{Length: block}, State: f.Data, Member: "data"}}, usage: &u.Index{},
		index:   jbd2.Index{Transactions: []jbd2.Transaction{{Sequence: 0, Revoked: []uint64{page}}, {Sequence: 0xffffffff, Blocks: []jbd2.Reference{ref}}}},
		byBlock: map[uint64][]change{page: {{ref: ref, order: 1}}}, revoked: map[uint64]int{page: 0}}
	s.history = h
	got, e := s.allocatedIndex(t.Context())
	if e != nil || got != h || h.pages == nil {
		t.Fatal(e)
	}
	return s, h, data
}

func TestAllocatedPageUsesHistoricalSlot(t *testing.T) {
	s, h, b := allocatedFixture(t)
	row, e := s.checkAllocated(t.Context(), h, 8, b)
	if e != nil || row == nil || row.order != 1 || !h.blocked(8, 1) {
		t.Fatal(row, e)
	}
	// A different observation cannot reuse the same prior slot.
	copyPage := bytes.Clone(b)
	copyPage[len(copyPage)-1]++
	if _, e = s.checkAllocated(t.Context(), h, 8, copyPage); !errors.Is(e, f.ErrCorrupt) {
		t.Fatal(e)
	}
	if _, e = s.checkAllocated(t.Context(), h, 8, b[:4095]); !errors.Is(e, f.ErrCorrupt) {
		t.Fatal(e)
	}
	if _, e = s.checkAllocated(t.Context(), h, 9, b); !errors.Is(e, f.ErrCorrupt) {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e = s.checkAllocated(ctx, h, 8, b); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	h.byBlock[8][0].ref.LogBlock = 1
	if _, e = s.checkAllocated(t.Context(), h, 8, b); !errors.Is(e, f.ErrCorrupt) {
		t.Fatal("inconsistent log location", e)
	}
}

func TestAllocatedCandidateBarriers(t *testing.T) {
	for _, reason := range []string{"no opt in", "system", "fixed", "directory", "conflict", "revoked together", "unavailable history", "no usage", "no mapping", "different page", "bad order", "unstable system map"} {
		t.Run(reason, func(t *testing.T) {
			s, h, b := allocatedFixture(t)
			switch reason {
			case "no opt in":
				s.scanAllocated = false
			case "system":
				s.d.system = []systemRange{{first: 7, end: 10, owner: 8}}
			case "fixed":
				s.d.reservedBlocks = map[int64]bool{8: true}
			case "directory":
				s.directories = map[uint64]dirLocation{8: {}}
			case "conflict":
				h.byBlock[8][0].ref.Escaped = true
			case "revoked together":
				h.revoked[8] = 1
			case "unavailable history":
				h.problem = "incomplete history"
			case "no usage":
				h.usage = nil
			case "no mapping":
				h.mapping = nil
			case "different page":
				h.byBlock[8][0].ref.Target++
			case "bad order":
				h.byBlock[8][0].order = 2
			case "unstable system map":
				s.issues = []f.Finding{{Check: "ext4 system allocation", Result: "incomplete"}}
				got, e := s.allocatedIndex(t.Context())
				if e != nil || got != nil {
					t.Fatal(e)
				}
				return
			}
			row, e := s.checkAllocated(t.Context(), h, 8, b)
			if e == nil || row != nil {
				t.Fatalf("admitted %+v", row)
			}
		})
	}
}

func FuzzAllocatedScope(fz *testing.F) {
	fz.Add(int64(8), int64(8), uint8(17), uint8(0))
	fz.Add(int64(8), int64(12), uint8(0), uint8(1))
	fz.Add(int64(-3), int64(-5), uint8(2), uint8(3))
	fz.Fuzz(func(t *testing.T, page, system int64, selector, order uint8) {
		d := &disk{geometry: geometry{blocks: 128, block: 4096}, reservedBlocks: map[int64]bool{11: true}}
		if system > 0 && system < 127 {
			d.system = []systemRange{{first: system, end: system + 1, owner: 8}}
		}
		s := &scanner{d: d, scanAllocated: selector&1 != 0, directories: map[uint64]dirLocation{32: {}}}
		h := &history{byBlock: map[uint64][]change{}, revoked: map[uint64]int{}, usage: &u.Index{}}
		if selector&2 != 0 {
			h.usage = nil
		}
		if selector&4 != 0 {
			h.problem = "incomplete"
		}
		if selector&8 != 0 {
			h.revoked[uint64(page)] = int(order)
		}
		if selector&16 != 0 {
			h.byBlock[uint64(page)] = []change{{order: 2}}
		}
		want := page > 0 && page < 128 && page != 11 && page != 32 && (system <= 0 || system >= 127 || system != page) && selector&23 == 17 && (selector&8 == 0 || order != 2)
		if s.mayObserve(h, page) != want {
			t.Fatalf("scope %d %d %d %d", page, system, selector, order)
		}
	})
}
