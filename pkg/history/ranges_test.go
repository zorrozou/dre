package history_test

import (
	"context"
	"errors"
	"math"
	"slices"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	h "github.com/zorrozou/dre/pkg/history"
)

var fileID = f.Key{Volume: "flash", Object: "9", Generation: "20", Stream: "data"}
var era = h.Window{Timeline: "v9", Start: 0, End: math.MaxUint64}

func tick(n uint64) h.Stamp { return h.Stamp{Timeline: era.Timeline, Order: n} }
func upd(n uint64, size int64, r ...f.Run) h.Update {
	return h.Update{Owner: fileID, Source: "node", Size: size, At: tick(n), Writes: r}
}
func rawRange(start, end, phys int64) f.Run {
	return f.Run{Span: f.Span{Offset: start, Length: end - start}, State: f.Data, Member: "data", Physical: phys}
}
func TestResolveBounds(t *testing.T) {
	ctx := t.Context()
	r := rawRange(0, 8, 0)
	events := []h.Update{upd(2, 8, r), upd(3, 4), upd(5, 10, rawRange(7, 9, 18)), upd(6, 0), upd(7, 7)}
	for _, n := range []uint64{1, 2, 3, 5, 6, 7} {
		im, e := h.ResolveRanges(ctx, era, tick(n), fileID, events)
		a := im.Fragments
		if e != nil || im.Owner != fileID || im.State != map[bool]h.State{true: h.Absent, false: h.Present}[n == 1] {
			t.Fatal(im, e)
		}
		switch n {
		case 1, 6:
			if im.Size != 0 || len(a) != 0 {
				t.Fatal(im)
			}
		case 2, 3:
			if len(a) != 1 || a[0].Run.Length != im.Size || a[0].At != tick(2) {
				t.Fatal(im)
			}
		case 5:
			if len(a) != 4 || a[1].At != tick(3) || a[1].Run.Length != 3 || a[2].Run.Physical != 18 || a[3].At != tick(3) {
				t.Fatal(im)
			}
		case 7:
			if len(a) != 1 || a[0].Run.State != f.Missing || a[0].At != tick(6) {
				t.Fatal(im)
			}
		}
	}
	events[2].Reset = true
	im, e := h.ResolveRanges(ctx, era, tick(5), fileID, events)
	if e != nil || len(im.Fragments) != 3 || im.Fragments[0].At != tick(5) || im.Fragments[0].Index != -1 {
		t.Fatal(im, e)
	}
	giant := upd(math.MaxUint64, math.MaxInt64, rawRange(math.MaxInt64-1, math.MaxInt64, 2))
	im, e = h.ResolveRanges(ctx, era, giant.At, fileID, []h.Update{giant})
	if e != nil || len(im.Fragments) != 2 || im.Fragments[0].Run.Length != math.MaxInt64-1 {
		t.Fatal(im, e)
	}
}
func TestResolveReject(t *testing.T) {
	ctx := t.Context()
	bad := func(events []h.Update, want error) {
		t.Helper()
		im, e := h.ResolveRanges(ctx, era, tick(4), fileID, events)
		if !errors.Is(e, want) || im.State == h.Present || im.Fragments != nil {
			t.Fatal(im, e, want)
		}
	}
	for _, mut := range []func(*h.Update){
		func(v *h.Update) { v.Owner.Stream = "alt" }, func(v *h.Update) { v.Owner.Generation = "30" }, func(v *h.Update) { v.Size = 2 }, func(v *h.Update) { v.Writes[0].Physical = math.MaxInt64 }, func(v *h.Update) { v.Writes = append(v.Writes, rawRange(1, 3, 2)) },
	} {
		a := upd(1, 4, rawRange(0, 3, 1))
		mut(&a)
		bad([]h.Update{a}, f.ErrCorrupt)
	}
	for _, mut := range []func(*h.Update){
		func(v *h.Update) { v.At.Timeline = "other" }, func(v *h.Update) { v.Source = "" }, func(v *h.Update) { v.Size = -1 },
	} {
		a := upd(1, 4)
		mut(&a)
		bad([]h.Update{a}, f.ErrRange)
	}
	bad([]h.Update{upd(9, 1), upd(1, 2), upd(9, 2)}, f.ErrCorrupt)
	bad(make([]h.Update, 1<<17+1), f.ErrBudget)
	bad([]h.Update{upd(1, 8, make([]f.Run, 1<<18+1)...)}, f.ErrBudget)
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	bad(nil, context.Canceled)
}
func TestResolveScattered(t *testing.T) {
	var a []h.Update
	for i := int64(0); i < 32768; i++ {
		a = append(a, upd(uint64(i), 32768, rawRange(i, i+1, i)))
	}
	im, e := h.ResolveRanges(t.Context(), era, tick(32767), fileID, a)
	if e != nil || len(im.Fragments) != 32768 {
		t.Fatal(e)
	}
	a = append(a, upd(32768, 32769))
	_, e = h.ResolveRanges(t.Context(), era, tick(32768), fileID, a)
	if !errors.Is(e, f.ErrBudget) {
		t.Fatal(e)
	}
	a = append(a, upd(32769, 32769, rawRange(0, 32769, 1)))
	im, e = h.ResolveRanges(t.Context(), era, tick(32769), fileID, a)
	if e != nil || len(im.Fragments) != 1 {
		t.Fatal(e)
	}
}
func TestResolveEncodedBudget(t *testing.T) {
	u := &f.Unit{Codec: "zlib", DecodedSize: 1024}
	for range 256 {
		u.Inputs = append(u.Inputs, f.EncodedRange{Member: "data", Length: 1})
	}
	events := []h.Update{upd(0, 1024, f.Run{Span: f.Span{Length: 1024}, State: f.Decoded, Unit: u})}
	for i := int64(1); i < 1024; i += 2 {
		events = append(events, upd(uint64(i), 1024, rawRange(i, i+1, 1)))
	}
	for _, n := range []uint64{511, 1024} {
		_, e := h.ResolveRanges(t.Context(), era, tick(n), fileID, events)
		if !errors.Is(e, f.ErrBudget) {
			t.Fatal(e)
		}
	}
}

// Compare backward interval selection to a byte-at-a-time forward model.
func FuzzResolveRanges(fz *testing.F) {
	fz.Add([]byte{15, 0, 15, 0, 6, 2, 4, 3, 15, 9, 5, 2, 55, 12, 22, 0})
	fz.Add([]byte{31, 0, 31, 0, 31, 1, 7, 0, 30, 22, 1, 4})
	fz.Fuzz(func(t *testing.T, b []byte) {
		if len(b) < 4 || len(b) > 1024 {
			return
		}
		type cell struct {
			state f.State
			pos   int64
		}
		var want []cell
		var events []h.Update
		order := uint64(b[len(b)-1]) % uint64(len(b)/4)
		for i := 0; i+3 < len(b); i += 4 {
			n := int(b[i] & 31)
			p := int(b[i+1]) % (n + 1)
			q := p + int(b[i+2])%(n-p+1)
			ev := upd(uint64(i/4), int64(n))
			ev.Reset = b[i]&32 != 0
			if p < q {
				r := rawRange(int64(p), int64(q), int64(1000+i))
				r.State = []f.State{f.Data, f.Inferred, f.Unreadable, f.Missing, f.Zero}[b[i+3]%5]
				if r.State != f.Data && r.State != f.Inferred {
					r.Physical = 0
					r.Member = ""
					r.Reason = "test"
				}
				ev.Writes = []f.Run{r}
			}
			events = append(events, ev)
			if ev.At.Order > order {
				continue
			}
			if ev.Reset {
				want = nil
			}
			for len(want) < n {
				want = append(want, cell{f.Missing, 0})
			}
			want = want[:n]
			for j := p; j < q; j++ {
				r := ev.Writes[0]
				want[j] = cell{r.State, 0}
				if r.Member != "" {
					want[j].pos = r.Physical + int64(j-p)
				}
			}
		}
		slices.Reverse(events)
		im, e := h.ResolveRanges(t.Context(), era, tick(order), fileID, events)
		if e != nil || im.State != h.Present || im.Size != int64(len(want)) {
			t.Fatal(im, e)
		}
		var got []cell
		for _, r := range im.Runs() {
			if int64(len(got)) != r.Offset || r.Length <= 0 || r.End() > im.Size {
				t.Fatal(im)
			}
			for i := int64(0); i < r.Length; i++ {
				v := cell{r.State, 0}
				if r.Member != "" {
					v.pos = r.Physical + i
				}
				got = append(got, v)
			}
		}
		if !slices.Equal(got, want) {
			t.Fatal(got, want)
		}
	})
}
