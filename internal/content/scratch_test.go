package content

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

type scratchRead func([]byte, int64) (int, error)

func (fn scratchRead) ReadAt(b []byte, at int64) (int, error) { return fn(b, at) }

func scratchSource(t testing.TB, meter *Meter, r io.ReaderAt, size int64) *Source {
	t.Helper()
	v, err := NewMeteredSource(r, "member", c.ViewDescriptor{ID: "drive", Read: c.Span{Length: size}}, nil, size, meter)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestJobScratchLimits(t *testing.T) {
	for _, n := range []int{128, minScratch - 1, minScratch, minScratch + 1, maxScratch, maxScratch + 1} {
		m := NewJobMeter(0)
		block := bytes.Repeat([]byte{91}, n)
		v := scratchSource(t, m, bytes.NewReader(block), int64(n))
		for range 2 {
			if e := v.Read(t.Context(), v.desc.Read, func(p Piece) error {
				if !bytes.Equal(p.Bytes, block) || cap(p.Bytes) != n {
					t.Fatal("callback", n)
				}
				return nil
			}); e != nil {
				t.Fatal(e)
			}
			expected := 0
			if n >= minScratch && n <= maxScratch {
				expected = n
			}
			s := m.scratch.spare
			if cap(s) != expected || bytes.Count(s[:cap(s)], []byte{0}) != cap(s) {
				t.Fatal("dirty or oversized spare", n, cap(s))
			}
		}
		if m.ReadBytes() != 2*int64(n) || m.Denied() {
			t.Fatal("meter")
		}
	}
	if NewMeter(0).scratch != nil {
		t.Fatal("independent view cached storage")
	}
}

func TestJobScratchRelease(t *testing.T) {
	const unit = 64 << 10
	m := NewJobMeter(0)
	spare := m.scratch.borrow(maxScratch)
	for i := range spare {
		spare[i] = 59
	}
	start := &spare[0]
	m.scratch.release(spare)
	abort := errors.New("abort")
	for _, mode := range []string{"ok", "callback", "reader", "count", "panic", "context", "consumer-panic"} {
		t.Run(mode, func(t *testing.T) {
			before := m.ReadBytes()
			var seen bool
			v := scratchSource(t, m, scratchRead(func(b []byte, off int64) (int, error) {
				if len(b) != unit || cap(b) != unit || off != 0 || &b[0] != start || bytes.Count(b, []byte{0}) != unit {
					t.Fatal("unexpected read buffer")
				}
				seen = true
				for i := range b {
					b[i] = 73
				}
				switch mode {
				case "reader":
					return 0, context.DeadlineExceeded
				case "count":
					return len(b) + 1, nil
				case "panic":
					panic(abort)
				}
				return len(b), nil
			}), unit)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if mode == "context" {
				cancel()
			}
			read := func() (err error) {
				defer func() {
					if problem := recover(); problem != nil {
						if (mode != "panic" && mode != "consumer-panic") || problem != abort {
							panic(problem)
						}
						err = abort
					}
				}()
				return v.Read(ctx, v.desc.Read, func(p Piece) error {
					if p.State != c.Data || bytes.Count(p.Bytes, []byte{73}) != unit {
						t.Fatal(p.Extent)
					}
					if mode == "consumer-panic" {
						panic(abort)
					}
					if mode == "callback" {
						return abort
					}
					return nil
				})
			}
			err := read()
			if mode == "ok" && err != nil || mode != "ok" && err == nil || seen != (mode != "context") {
				t.Fatal(mode, err, seen)
			}
			want := int64(unit)
			if mode == "reader" || mode == "context" {
				want = 0
			}
			if m.ReadBytes()-before != want {
				t.Fatal("budget", m.ReadBytes()-before)
			}
			s := m.scratch.spare
			if cap(s) != maxScratch || &s[:1][0] != start || bytes.Count(s[:cap(s)], []byte{0}) != cap(s) {
				t.Fatal("retained data")
			}
		})
	}
}

func TestJobScratchNestedBudget(t *testing.T) {
	const size = 96 << 10
	const rest = 43 << 10
	m := NewJobMeter(size + rest)
	outer := scratchSource(t, m, bytes.NewReader(bytes.Repeat([]byte{8}, size)), size)
	inner := scratchSource(t, m, bytes.NewReader(bytes.Repeat([]byte{47}, size)), size)
	e := outer.Read(t.Context(), outer.desc.Read, func(p Piece) error {
		calls := 0
		e := inner.Read(t.Context(), inner.desc.Read, func(q Piece) error {
			calls++
			if &q.Bytes[0] == &p.Bytes[0] || len(q.Bytes) != rest || cap(q.Bytes) != rest || bytes.Count(q.Bytes, []byte{47}) != rest {
				t.Fatal("inner window")
			}
			return nil
		})
		if !errors.Is(e, c.ErrBudget) || calls != 1 || bytes.Count(p.Bytes, []byte{8}) != size {
			t.Fatal(e, calls)
		}
		return nil
	})
	if e != nil || !m.Denied() || m.ReadBytes() != size+rest || cap(m.scratch.spare) != size {
		t.Fatal(e, m.ReadBytes())
	}
}

func TestJobScratchConcurrent(t *testing.T) {
	const width = 8
	const size = 128 << 10
	const rounds = 12
	m := NewJobMeter(0)
	readers := make([]*Source, width)
	for j := range readers {
		readers[j] = scratchSource(t, m, bytes.NewReader(bytes.Repeat([]byte{byte(j + 1)}, size)), size)
	}
	// Hold all first callbacks at once. They must see distinct, stable data.
	var inside, finished sync.WaitGroup
	inside.Add(width)
	finished.Add(width)
	for j, v := range readers {
		go func() {
			defer finished.Done()
			for i := range rounds {
				err := v.Read(t.Context(), v.desc.Read, func(p Piece) error {
					if i == 0 {
						inside.Done()
						inside.Wait()
					}
					if len(p.Bytes) != size || bytes.Count(p.Bytes, []byte{byte(j + 1)}) != size {
						return fmt.Errorf("member %d read %d", j, i)
					}
					return nil
				})
				if err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	finished.Wait()
	spare := m.scratch.spare
	if m.ReadBytes() != rounds*width*size || cap(spare) != size || bytes.Count(spare[:size], []byte{0}) != size {
		t.Fatal(m.ReadBytes(), cap(spare))
	}
}

func BenchmarkJobScratch(b *testing.B) {
	const size = 1 << 20
	data := bytes.Repeat([]byte{33}, size)
	for _, buffered := range []bool{false, true} {
		b.Run(fmt.Sprintf("reuse=%v", buffered), func(b *testing.B) {
			m := NewMeter(0)
			if buffered {
				m = NewJobMeter(0)
			}
			v := scratchSource(b, m, bytes.NewReader(data), size)
			sum := byte(0)
			consume := func(p Piece) error { sum ^= p.Bytes[len(data)-1]; return nil }
			if e := v.Read(b.Context(), v.desc.Read, consume); e != nil {
				b.Fatal(e)
			}
			b.ReportAllocs()
			b.SetBytes(size)
			for b.Loop() {
				if e := v.Read(b.Context(), v.desc.Read, consume); e != nil {
					b.Fatal(e)
				}
			}
			if m.ReadBytes() != int64(b.N+1)*size || sum != byte((b.N+1)%2)*33 {
				b.Fatal(m.ReadBytes(), sum)
			}
		})
	}
}

func TestScratchIgnoresPreviousBytes(t *testing.T) {
	const size = 64 << 10
	// A callback may change the borrowed bytes. A different input of the
	// same job must never receive that content in its scratch space.
	meter := NewJobMeter(0)
	forbidden := bytes.Repeat([]byte{111}, size)
	source := scratchSource(t, meter, bytes.NewReader(forbidden), size)
	if err := source.Read(t.Context(), source.desc.Read, func(p Piece) error {
		for i := range p.Bytes {
			p.Bytes[i] = 217
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	fresh := bytes.Repeat([]byte{39}, size)
	next := scratchSource(t, meter, scratchRead(func(b []byte, at int64) (int, error) {
		if at == 0 {
			if !bytes.Equal(b, make([]byte, size)) {
				t.Fatal("stale data")
			}
			copy(b, fresh[:421])
			return 421, io.ErrUnexpectedEOF
		}
		if at != 421 || len(b) != size-421 || cap(b) != size-421 {
			t.Fatal(at, len(b), cap(b))
		}
		return copy(b, fresh[421:]), nil
	}), size)
	var got []byte
	if err := next.Read(t.Context(), next.desc.Read, func(p Piece) error {
		if cap(p.Bytes) != len(p.Bytes) || p.Offset != int64(len(got)) {
			t.Fatal(p.Extent)
		}
		got = append(got, p.Bytes...)
		return nil
	}); err != nil || !bytes.Equal(got, fresh) || meter.ReadBytes() != 2*size {
		t.Fatal(err, len(got), meter.ReadBytes())
	}
}
