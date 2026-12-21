package fsdriver_test

import (
	"bytes"
	"context"
	"errors"
	"math"
	"testing"

	fs "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestSplitAndMissingMember(t *testing.T) {
	a, _ := fs.ReaderView("a", "1", bytes.NewReader([]byte("12ab")), 4, nil)
	b, _ := fs.ReaderView("b", "1", bytes.NewReader([]byte("cd34")), 4, nil)
	for _, absent := range []bool{false, true} {
		members := []fs.Member{{ID: "b", Role: "data", Version: "v1", Size: 4, View: b}, {ID: "a", Role: "data", Version: "v1", Size: 4, View: a}}
		if absent {
			members[0].View = nil
		}
		v, e := fs.NewVolume("pair", "tx:2", members)
		if e != nil {
			t.Fatal(e)
		}
		members[1].ID = "changed"
		if _, e = v.Single(); e == nil {
			t.Fatal("multi-device mistaken for single")
		}
		runs := []fs.Run{
			{Span: fs.Span{Length: 2}, Member: "a", Physical: 2, State: fs.Data},
			{Span: fs.Span{Offset: 2, Length: 2}, Member: "b", State: fs.Data},
			{Span: fs.Span{Offset: 4, Length: 2}, State: fs.Zero, Reason: "sparse file"}}
		view, e := v.Map("logical", 6, runs)
		if e != nil {
			t.Fatal(e)
		}
		data, ok, e := fs.Exact(context.Background(), view, 0, 6)
		if e != nil || ok == absent {
			t.Fatal(data, ok, e)
		}
		if !absent && !bytes.Equal(data, []byte("abcd\x00\x00")) {
			t.Fatal(data)
		}
		var states []fs.State
		e = view.Read(context.Background(), fs.Span{Length: 6}, func(p fs.Piece) error { states = append(states, p.State); return nil })
		if e != nil || len(states) != 3 || states[2] != fs.Zero || (states[1] == fs.Missing) != absent {
			t.Fatal(states, e)
		}
		for _, bad := range []string{"overlap", "past", "unexpected", "trailing"} {
			rr := append([]fs.Run(nil), runs...)
			switch bad {
			case "overlap":
				rr[1].Offset--
			case "past":
				rr[0].Physical = math.MaxInt64
			case "unexpected":
				rr[0].Member = "c"
			case "trailing":
				rr = rr[:2]
			}
			if _, e = v.Map("bad", 6, rr); e == nil {
				t.Fatal(bad)
			}
		}
	}
}
func TestLimitsAndRebase(t *testing.T) {
	raw, _ := fs.ReaderView("a", "v1", bytes.NewReader([]byte("abcd1234")), 8, nil)
	part, e := fs.Slice(raw, "p", fs.Span{Offset: 4, Length: 4})
	if e != nil {
		t.Fatal(e)
	}
	data, ok, e := fs.Exact(context.Background(), part, 0, 4)
	if !ok || e != nil || string(data) != "1234" {
		t.Fatal(data, e)
	}
	if _, ok, _ = fs.Exact(context.Background(), part, 2, 3); ok {
		t.Fatal("view escape")
	}
	if _, e = fs.Block(fs.Span{Length: 8192}, math.MaxUint64, 1, 512); e == nil {
		t.Fatal("overflow")
	}
	w, e := fs.Block(fs.Span{Offset: 3, Length: 8192}, 1, 1, 4096)
	if e != nil || w.Offset != 4099 || w.Length != 4096 {
		t.Fatal(w, e)
	}
	if _, e = fs.Add(math.MaxInt64, 1); e == nil {
		t.Fatal("wrap")
	}
	seen := fs.NewWalkGuard(2)
	if seen.Visit(21) != nil || seen.Visit(42) != nil || !errors.Is(seen.Visit(21), fs.ErrCorrupt) || !errors.Is(seen.Visit(12), fs.ErrBudget) {
		t.Fatal("guard")
	}
}

// The bytes of a present-day thin volume and of an old file can have
// different availability while covering the very same logical range.
type temporal struct{ fs.View }

func (v temporal) Read(ctx context.Context, w fs.Span, fn func(fs.Piece) error) error {
	return v.View.Read(ctx, w, func(p fs.Piece) error {
		if p.Offset == 0 {
			p.Mapping = &fs.Mapping{View: "outer", Kind: "selected", Next: &fs.Mapping{View: "base", Kind: "fallback", CurrentOnly: true}}
		}
		return fn(p)
	})
}
func TestHistoricalObject(t *testing.T) {
	a, _ := fs.ReaderView("a", "1", bytes.NewReader([]byte("X\x00")), 2, nil)
	base, _ := fs.NewVolume("dev", "1", []fs.Member{{ID: "a", Role: "data", Version: "1", Size: 2, View: a}})
	v, e := base.Map("inner", 3, []fs.Run{
		{Span: fs.Span{Length: 1}, Member: "a", State: fs.Data},
		{Span: fs.Span{Offset: 1, Length: 1}, Member: "a", Physical: 1, State: fs.Data},
		{Span: fs.Span{Offset: 2, Length: 1}, State: fs.Zero, Reason: "currently unallocated"},
	})
	if e != nil {
		t.Fatal(e)
	}
	vol, e := fs.NewVolume("volume", "1", []fs.Member{{ID: "d", Role: "data", Version: "1", Size: 3, View: temporal{v}}})
	if e != nil {
		t.Fatal(e)
	}
	for _, status := range []string{fs.Live, fs.Deleted, fs.Historical, fs.Unknown} {
		obj := fs.Object{Status: status, Size: 4, Runs: []fs.Run{
			{Span: fs.Span{Length: 3}, Member: "d", State: fs.Data},
			{Span: fs.Span{Offset: 3, Length: 1}, State: fs.Zero, Reason: "sparse file"},
		}}
		view, e := vol.MapObject("o", obj)
		if status == fs.Unknown {
			if e == nil {
				t.Fatal("unknown status")
			}
			continue
		}
		if e != nil {
			t.Fatal(e)
		}
		states := []fs.State{fs.Missing, fs.Data, fs.Missing, fs.Zero}
		if status == fs.Live {
			states = []fs.State{fs.Data, fs.Data, fs.Zero, fs.Zero}
		}
		count := 0
		e = view.Read(context.Background(), fs.Span{Length: 4}, func(p fs.Piece) error {
			if p.State != states[count] || p.Length != 1 || len(p.Bytes) == 0 != (p.State == fs.Missing) {
				t.Fatal(status, p)
			}
			count++
			return nil
		})
		if e != nil || count != 4 {
			t.Fatal(status, e, count)
		}
	}
}
