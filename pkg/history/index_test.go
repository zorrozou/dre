package history_test

import (
	"context"
	"errors"
	"math"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	h "github.com/zorrozou/dre/pkg/history"
)

type event = h.Record[int, uint64]

func TestBoundaries(t *testing.T) {
	w := h.Window{Timeline: "dataset A", Start: 10, End: math.MaxUint64}
	ctx := context.Background()
	rows := []event{
		{Key: 1, Order: 12, State: h.Present, Value: 21},
		{Key: 1, Order: 14, State: h.Revoked, Value: 43},
		{Key: 1, Order: math.MaxUint64, State: h.Present, Value: 81},
		{Key: 1, Order: 18, State: h.Unavailable, Value: 44},
		{Key: 1, Order: 20, State: h.Present, Value: 49},
		{Key: 1, Order: 20, State: h.Revoked},
		{Key: 2, Order: 10, State: h.Present, Value: 99},
	}
	ix, e := h.New(ctx, w, rows)
	if e != nil {
		t.Fatal(e)
	}
	clear(rows)
	for _, c := range []struct {
		k        int
		at, when uint64
		want     h.State
		value    uint64
	}{
		{1, 10, 0, h.Absent, 0}, {1, 12, 12, h.Present, 21}, {1, 13, 12, h.Present, 21},
		{1, 14, 14, h.Revoked, 0}, {1, 15, 14, h.Revoked, 0}, {1, 19, 18, h.Unavailable, 0},
		{1, 20, 20, h.Conflict, 0}, {1, 21, 20, h.Conflict, 0},
		{1, math.MaxUint64, math.MaxUint64, h.Present, 81}, {2, 16, 10, h.Present, 99},
		{3, 18, 0, h.Absent, 0},
	} {
		record, e := ix.At(ctx, c.k, h.Stamp{Timeline: w.Timeline, Order: c.at})
		if e != nil || record.Key != c.k || record.State != c.want || record.Order != c.when || record.Value != c.value {
			t.Fatal(c, record, e)
		}
	}
	for _, cut := range []h.Stamp{{Timeline: w.Timeline, Order: 9}, {Timeline: "dataset B", Order: 15}, {Order: 15}} {
		if _, e := ix.At(ctx, 1, cut); !errors.Is(e, f.ErrRange) {
			t.Fatal(e)
		}
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, e := ix.At(canceled, 1, h.Stamp{}); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if _, e := h.New(canceled, w, rows); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
func TestInvalidEvents(t *testing.T) {
	w := h.Window{Timeline: "journal", Start: 1, End: 3}
	for _, r := range []event{{Order: 0, State: h.Present}, {Order: 4, State: h.Revoked}, {Order: 1, State: h.Conflict}, {Order: 2, State: h.Absent}} {
		if _, e := h.New(context.Background(), w, []event{r}); !errors.Is(e, f.ErrRange) {
			t.Fatal(r, e)
		}
	}
	for _, bad := range []h.Window{{}, {Timeline: "k", Start: 2, End: 1}} {
		if _, e := h.New[int, int](context.Background(), bad, nil); !errors.Is(e, f.ErrRange) {
			t.Fatal(bad, e)
		}
	}
}

func FuzzLookup(fz *testing.F) {
	fz.Add([]byte{1, 2, 4, 0, 199, 133, 211, 16}, byte(42), byte(1))
	fz.Add([]byte{43, 2, 3, 2, 3, 250, 2, 3}, byte(255), byte(2))
	fz.Fuzz(func(t *testing.T, data []byte, when, key byte) {
		if len(data) > 512 {
			return
		}
		ctx := context.Background()
		w := h.Window{Timeline: "sample", Start: 0, End: 255}
		query := int(key % 4)
		var rows []event
		want := event{Key: query}
		for i := 0; i+2 < len(data); i += 3 {
			r := event{Key: int(data[i] % 4), Order: uint64(data[i+1]), State: h.State(data[i+2]%3) + 1, Value: uint64(i + 1)}
			rows = append(rows, r)
			if r.Key != query || r.Order > uint64(when) || r.Order < want.Order {
				continue
			}
			if r.Order == want.Order && want.State != h.Absent {
				r.State = h.Conflict
			}
			if r.State != h.Present {
				r.Value = 0
			}
			want = r
		}
		ix, e := h.New(ctx, w, rows)
		if e != nil {
			t.Fatal(e)
		}
		record, e := ix.At(ctx, query, h.Stamp{Timeline: w.Timeline, Order: uint64(when)})
		if e != nil || record != want {
			t.Fatal(e, record, want)
		}
	})
}
