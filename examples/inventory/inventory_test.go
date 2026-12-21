package inventory_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	h "github.com/zorrozou/dre/pkg/history"
	i "github.com/zorrozou/dre/pkg/inventory"
)

func key(t *testing.T, pool, raw, version string) i.Key {
	t.Helper()
	k, e := i.NewKey(pool, []byte(raw), version)
	if e != nil {
		t.Fatal(e)
	}
	return k
}
func source(t *testing.T, id string, b []byte, gaps []f.Span) f.Member {
	t.Helper()
	size := int64(len(b))
	v, e := f.ReaderView(id, "frozen", bytes.NewReader(b), size, gaps)
	if e != nil {
		t.Fatal(e)
	}
	return f.Member{ID: id, Role: "object", Version: "frozen", View: v, Size: size}
}
func location(member string, at int64) i.Location {
	return i.Location{Member: member, Version: "frozen", Offset: at}
}
func accept(_ context.Context, _ i.Key, _ f.Run, _ []byte) (string, error) { return "", nil }
func TestInventory(t *testing.T) {
	raw := "a//b/../x"
	k := key(t, "bucket", raw, "v1")
	k2 := key(t, "bucket", raw, "v2")
	clean := key(t, "bucket", "a/x", "v1")
	b := []byte("!ABCDE!ABXDE!00000!")
	v, e := f.NewVolume("image", "frozen", []f.Member{source(t, "one", b, nil)})
	if e != nil {
		t.Fatal(e)
	}
	entries := []i.Entry{
		{Key: k, State: h.Present, Size: 5, Unit: 2, Copies: []i.Location{location("one", 7), location("one", 1)}},
		{Key: k2, State: h.Revoked}, {Key: clean, State: h.Unavailable},
		{Key: key(t, "bucket", "a/x/", "v1"), State: h.Present},
		{Key: key(t, "other", raw, "v1"), State: h.Present, Size: 5, Unit: 2, Copies: []i.Location{location("one", 13)}},
	}
	m, e := i.New(t.Context(), v, "snapshot", entries)
	if e != nil {
		t.Fatal(e)
	}
	entries[0].Copies[0].Offset = 13
	entry, e := m.Lookup(k)
	if e != nil {
		t.Fatal(e)
	}
	entry.Copies[0].Offset = 13
	empty, e := m.Lookup(entries[3].Key)
	if e != nil || empty.Size != 0 || empty.State != h.Present {
		t.Fatal(empty, e)
	}
	// One interior slice covers three independently checked units, including
	// the short last unit. The first and last replica are intact.
	w := f.Span{Offset: 17, Length: 4}
	parts := []i.Part{{Span: w, Key: k, ObjectOffset: 1}}
	r, e := m.Resolve(t.Context(), w, parts, accept)
	if e != nil || len(r) != 3 || r[0].Run.Physical != 8 || r[1].State != h.Conflict || r[1].Run.State != f.Missing || r[2].Run.Physical != 11 {
		t.Fatal(r, e)
	}
	actual := "ABCDE"
	calls := 0
	r, e = m.Resolve(t.Context(), w, parts, func(_ context.Context, id i.Key, x f.Run, b []byte) (string, error) {
		calls++
		if id != k || string(b) != actual[x.Offset:x.End()] {
			return "mismatch", nil
		}
		return "", nil
	})
	if e != nil || calls != 6 || r[1].Run.Physical != 3 || r[1].Copies[0].Verdict != f.ReplicaRejected {
		t.Fatal(r, e)
	}
	var got []byte
	for _, x := range r {
		if x.State != h.Present || x.Snapshot != "snapshot" || x.Part.Key != k {
			t.Fatal(x)
		}
		got = append(got, b[x.Run.Physical:x.Run.Physical+x.Run.Length]...)
	}
	if string(got) != "BCDE" {
		t.Fatal(got)
	}
	for _, tt := range []struct {
		k     i.Key
		state h.State
	}{
		{k2, h.Revoked}, {clean, h.Unavailable}, {key(t, "bucket", raw, "v0"), h.Absent},
		{key(t, "bucket", "a/\x00\xff", "v1"), h.Absent},
	} {
		a, e := m.Resolve(t.Context(), w, []i.Part{{Span: w, Key: tt.k}}, func(context.Context, i.Key, f.Run, []byte) (string, error) {
			t.Fatal("read past barrier")
			return "", nil
		})
		if e != nil || len(a) != 1 || a[0].State != tt.state || a[0].Run.State != f.Missing || a[0].Run.Member != "" {
			t.Fatal(a, e)
		}
	}
}
func TestPreflight(t *testing.T) {
	k := key(t, "a", "b", "c")
	v, e := f.NewVolume("image", "frozen", []f.Member{source(t, "one", []byte("abcdef"), nil)})
	if e != nil {
		t.Fatal(e)
	}
	good := i.Entry{Key: k, State: h.Present, Size: 5, Unit: 1, Copies: []i.Location{location("one", 1)}}
	for _, change := range []func(*i.Entry){
		func(v *i.Entry) { v.Unit = 0 }, func(v *i.Entry) { v.Size = 6 }, func(v *i.Entry) { v.Copies = nil },
		func(v *i.Entry) { v.Copies[0].Version = "prior" }, func(v *i.Entry) { v.Copies[0].Offset = math.MaxInt64 },
		func(v *i.Entry) { v.Copies = append(v.Copies, location("one", 0)) },
		func(v *i.Entry) { v.Key.RawHex = "AA" }, func(v *i.Entry) { v.Key.Version = "" },
		func(v *i.Entry) { v.State = h.Revoked }, func(v *i.Entry) { v.State = h.Conflict },
	} {
		x := good
		x.Copies = slices.Clone(good.Copies)
		change(&x)
		if _, e := i.New(t.Context(), v, "s", []i.Entry{x}); e == nil {
			t.Fatal(x)
		}
	}
	if _, e := i.New(t.Context(), v, "s", []i.Entry{good, good}); !errors.Is(e, f.ErrCorrupt) {
		t.Fatal(e)
	}
	m, e := i.New(t.Context(), v, "s", []i.Entry{good})
	if e != nil {
		t.Fatal(e)
	}
	w := f.Span{Length: 5}
	a := i.Part{Key: k, Span: f.Span{Length: 4}}
	for _, b := range []i.Part{
		{Key: k, Span: f.Span{Offset: 4, Length: 1}, ObjectOffset: 5},
		{Key: k, Span: f.Span{Offset: 3, Length: 1}},
		{Key: k, Span: f.Span{Offset: 5, Length: 1}},
		{Key: k, Span: f.Span{Offset: 4, Length: 1}, ObjectOffset: math.MaxInt64},
	} {
		r, e := m.Resolve(t.Context(), w, []i.Part{a, b}, func(context.Context, i.Key, f.Run, []byte) (string, error) {
			t.Fatal("late validation")
			return "", nil
		})
		if e == nil || r != nil {
			t.Fatal(b)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	r, e := m.Resolve(ctx, a.Span, []i.Part{a}, func(context.Context, i.Key, f.Run, []byte) (string, error) { cancel(); return "", nil })
	if e != context.Canceled || r != nil {
		t.Fatal(e)
	}
}

func TestObjectStripes(t *testing.T) {
	const n = 2717921
	const width, unit, size = 3, 65536, 262144
	data := make([]byte, n)
	for j := range data {
		data[j] = byte(j*71 + j/4093 + j/131071)
	}
	// Place whole stripes by dealing consecutive chunks into width buckets,
	// opening a fresh set whenever the first bucket reaches object capacity.
	objects := map[int][]byte{}
	base, lane := 0, 0
	for j := 0; j < n; j += unit {
		if lane == 0 && len(objects[base]) == size {
			base += width
		}
		objects[base+lane] = append(objects[base+lane], data[j:min(n, j+unit)]...)
		lane = (lane + 1) % width
	}
	var mm []f.Member
	var entries []i.Entry
	get := func(z uint64) (i.Key, error) {
		return i.NewKey("data-pool", []byte(fmt.Sprintf("1000.%08x", z)), "snapshot")
	}
	for j := range len(objects) {
		k, e := get(uint64(j))
		if e != nil {
			t.Fatal(e)
		}
		name := fmt.Sprint(j)
		mm = append(mm, source(t, name, objects[j], nil))
		entries = append(entries, i.Entry{Key: k, Size: int64(len(objects[j])), Unit: 16384, State: h.Present, Copies: []i.Location{location(name, 0)}})
	}
	slices.Reverse(mm)
	v, e := f.NewVolume("pool", "frozen", mm)
	if e != nil {
		t.Fatal(e)
	}
	m, e := i.New(t.Context(), v, "snap", entries)
	if e != nil {
		t.Fatal(e)
	}
	stripe := i.Stripe{Width: width, Unit: unit, ObjectSize: size}
	w := f.Span{Offset: 7, Length: n - 7}
	parts, e := stripe.Parts(t.Context(), w, get)
	if e != nil {
		t.Fatal(e)
	}
	// The data check here uses the fixture oracle. A driver needs independent
	// checksums and snapshot bindings from the actual format.
	set, e := m.Resolve(t.Context(), w, parts, func(_ context.Context, k i.Key, s f.Run, b []byte) (string, error) {
		for j, entry := range entries {
			if entry.Key == k && bytes.Equal(b, objects[j][s.Offset:s.End()]) {
				return "", nil
			}
		}
		return "object mismatch", nil
	})
	if e != nil {
		t.Fatal(e)
	}
	var runs []f.Run
	for _, x := range set {
		r := x.Run
		r.Offset -= 7
		runs = append(runs, r)
	}
	view, e := v.Map("file", w.Length, runs)
	if e != nil {
		t.Fatal(e)
	}
	got, ok, e := f.Exact(t.Context(), view, 0, w.Length)
	if e != nil || !ok || !bytes.Equal(got, data[7:]) {
		t.Fatal(e)
	}
	t.Log(len(objects), "objects", len(parts), "stripes", len(set), "units", len(got), "bytes")
}

func TestObjectBudgets(t *testing.T) {
	ctx := t.Context()
	k := key(t, "x", "a", "t")
	huge := int64(math.MaxInt64)
	stripe := i.Stripe{Width: huge, Unit: 1, ObjectSize: huge}
	cb := func(index uint64) (i.Key, error) { return k, nil }
	near := f.Span{Offset: huge - 1, Length: 1}
	if rows, e := stripe.Parts(ctx, near, cb); e != nil || len(rows) != 1 || rows[0].ObjectOffset != 0 {
		t.Fatal(rows, e)
	}
	if _, e := stripe.Parts(ctx, f.Span{Length: 65537}, cb); e != f.ErrBudget {
		t.Fatal(e)
	}
	stripe.Width = 1
	if rows, e := stripe.Parts(ctx, near, cb); e != nil || rows[0].ObjectOffset != huge-1 {
		t.Fatal(rows, e)
	}
	v, e := f.NewVolume("v", "frozen", []f.Member{{ID: "one", Version: "frozen", Role: "object", Size: huge}})
	if e != nil {
		t.Fatal(e)
	}
	for _, unit := range []int64{1, 16 << 20} {
		m, e := i.New(ctx, v, "s", []i.Entry{{Key: k, Unit: unit, Size: huge, State: h.Present, Copies: []i.Location{location("one", 0)}}})
		if e != nil {
			t.Fatal(e)
		}
		w := f.Span{Length: (64 << 20) + 1}
		rows, e := m.Resolve(ctx, w, []i.Part{{Key: k, Span: w}}, accept)
		if !errors.Is(e, f.ErrBudget) || rows != nil {
			t.Fatal(e)
		}
		rows, e = m.Resolve(ctx, near, []i.Part{{Key: k, Span: near, ObjectOffset: huge - 1}}, accept)
		if e != nil || len(rows) != 1 || rows[0].Run.State != f.Missing || rows[0].Checked.End() != huge {
			t.Fatal(rows, e)
		}
	}
}

func FuzzObjectStripes(fz *testing.F) {
	fz.Add(byte(1), byte(1), byte(1), uint16(7), byte(77))
	fz.Add(byte(11), byte(7), byte(4), uint16(81), byte(9))
	fz.Fuzz(func(t *testing.T, u, w, height byte, offset uint16, length byte) {
		width, unit, cap := int64(w%8+1), int64(u%16+1), int64(height%9+1)
		start := int64(offset % 1024)
		span := f.Span{Offset: start, Length: int64(length%64 + 1)}
		recipe := i.Stripe{Width: width, Unit: unit, ObjectSize: unit * cap}
		keyAt := func(index uint64) (i.Key, error) {
			return i.NewKey("pool", []byte{byte(index >> 8), byte(index)}, "version")
		}
		parts, e := recipe.Parts(t.Context(), span, keyAt)
		if e != nil {
			t.Fatal(e)
		}
		var item int
		var group, lane, cycle, within int64
		for at := int64(0); at < span.End(); at++ {
			if at >= start {
				if item >= len(parts) {
					t.Fatal("short")
				}
				p := parts[item]
				if at < p.Offset || at >= p.End() {
					t.Fatal(at, p)
				}
				id, _ := keyAt(uint64(group + lane))
				if p.Key != id || p.ObjectOffset+(at-p.Offset) != cycle*unit+within {
					t.Fatal(at, p)
				}
				if at+1 == p.End() {
					item++
				}
			}
			within++
			if within == unit {
				within = 0
				lane++
				if lane == width {
					lane = 0
					cycle++
					if cycle == cap {
						cycle = 0
						group += width
					}
				}
			}
		}
		if item != len(parts) {
			t.Fatal(item, len(parts))
		}
	})
}
