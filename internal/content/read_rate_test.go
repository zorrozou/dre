package content

import (
	"context"
	"errors"
	"io"
	"math"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	c "github.com/zorrozou/dre/internal/contracts"
)

type timedInput func([]byte, int64) (int, error)

func (r timedInput) ReadAt(b []byte, p int64) (int, error) { return r(b, p) }

func pacedInput(t *testing.T, m *Meter, id string, r timedInput, gaps ...c.Span) *Source {
	t.Helper()
	s, e := NewMeteredSource(r, id, c.ViewDescriptor{ID: "view-" + id, Read: c.Span{Length: 4096}}, gaps, 1024, m)
	if e != nil {
		t.Fatal(e)
	}
	return s
}

func ignoreRead(Piece) error { return nil }

func TestIndependentPhysicalRates(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		caps := map[string]int64{"slow": 1024, "fast": 2048, "free": 0}
		m, e := NewPacedJobMeter(0, caps)
		if e != nil {
			t.Fatal(e)
		}
		caps["slow"] = 1
		// Two readers of one physical ID must share a clock. A second
		// member with an unrelated rate must proceed while both wait.
		type hit struct {
			name string
			at   time.Duration
		}
		calls := make(chan hit, 8)
		errs := make(chan error, 4)
		for _, id := range []string{"slow", "slow", "fast", "free"} {
			reader := pacedInput(t, m, id, func(b []byte, off int64) (int, error) {
				calls <- hit{id, time.Since(start)}
				return len(b), nil
			})
			go func() { errs <- reader.Read(t.Context(), c.Span{Length: 1024}, ignoreRead) }()
		}
		for range 4 {
			if e := <-errs; e != nil {
				t.Fatal(e)
			}
		}
		want := []hit{{"free", 0}, {"fast", time.Second / 2}, {"slow", time.Second}, {"slow", 2 * time.Second}}
		if len(calls) != len(want) {
			t.Fatal(len(calls))
		}
		for _, item := range want {
			if got := <-calls; got != item {
				t.Fatal(got, item)
			}
		}
		if m.ReadBytes() != 4096 {
			t.Fatal(m.ReadBytes())
		}
	})
}

func TestPacedCancelAndRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, e := NewPacedJobMeter(2048, map[string]int64{"a": 512})
		if e != nil {
			t.Fatal(e)
		}
		n := 0
		r := pacedInput(t, m, "a", func(b []byte, p int64) (int, error) { n++; return len(b), nil })
		invoke := func() (context.CancelFunc, <-chan error) {
			ctx, stop := context.WithCancel(t.Context())
			done := make(chan error, 1)
			go func() { done <- r.Read(ctx, c.Span{Length: 1024}, ignoreRead) }()
			synctest.Wait()
			return stop, done
		}
		a, ea := invoke()
		b, eb := invoke()
		b()
		if !errors.Is(<-eb, context.Canceled) {
			t.Fatal("queued cancellation")
		}
		a()
		if !errors.Is(<-ea, context.Canceled) {
			t.Fatal("timer cancellation")
		}
		if n != 0 || m.ReadBytes() != 0 || m.Denied() {
			t.Fatal(n, m.ReadBytes())
		}
		start := time.Now()
		ctx, stop := context.WithTimeout(t.Context(), time.Second)
		defer stop()
		if e = r.Read(ctx, c.Span{Length: 1024}, ignoreRead); !errors.Is(e, context.DeadlineExceeded) || n != 0 || m.ReadBytes() != 0 {
			t.Fatal(e, n)
		}
		if e = r.Read(t.Context(), c.Span{Length: 2049}, ignoreRead); !errors.Is(e, c.ErrBudget) {
			t.Fatal(e)
		}
		if n != 2 || m.ReadBytes() != 2048 || !m.Denied() || time.Since(start) != 5*time.Second {
			t.Fatal(n, m.ReadBytes(), time.Since(start))
		}
	})
}

func TestPacedFaultAndGap(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, e := NewPacedJobMeter(0, map[string]int64{"a": 1024})
		if e != nil {
			t.Fatal(e)
		}
		start := time.Now()
		type sample struct {
			off    int64
			length int
			at     time.Duration
		}
		var calls []sample
		r := pacedInput(t, m, "a", func(b []byte, off int64) (int, error) {
			calls = append(calls, sample{off, len(b), time.Since(start)})
			if off <= 512 && off+int64(len(b)) > 512 {
				return 0, io.ErrUnexpectedEOF
			}
			if off == 1536 {
				return 128, io.ErrUnexpectedEOF
			}
			return len(b), nil
		}, c.Span{Offset: 1024, Length: 512})
		var lost, missing, read int64
		e = r.Read(t.Context(), c.Span{Length: 2048}, func(x Piece) error {
			switch x.State {
			case c.Data:
				read += x.Length
			case c.Missing:
				missing += x.Length
			case c.Unreadable:
				lost += x.Length
			default:
				t.Fatal(x.State)
			}
			return nil
		})
		want := []sample{{0, 1024, time.Second}, {0, 512, 1500 * time.Millisecond}, {512, 512, 2 * time.Second},
			{1536, 512, 2500 * time.Millisecond}, {1664, 384, 2875 * time.Millisecond}}
		if e != nil || !slices.Equal(calls, want) || lost != 512 || missing != 512 || read != 1024 || m.ReadBytes() != read {
			t.Fatal(e, calls, lost, missing, read, m.ReadBytes())
		}
	})
}

func TestPacedBoundaries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, rates := range []map[string]int64{{"a": -1}, {"": 1}} {
			if _, e := NewPacedJobMeter(0, rates); e == nil {
				t.Fatal(rates)
			}
		}
		m, e := NewPacedJobMeter(0, map[string]int64{"a": 1024, "b": math.MaxInt64, "c": 1})
		if e != nil {
			t.Fatal(e)
		}
		start := time.Now()
		if e = m.pace["b"].wait(t.Context(), 16<<20); e != nil || time.Since(start) != time.Nanosecond {
			t.Fatal(e, time.Since(start))
		}
		start = time.Now()
		if e = m.pace["c"].wait(t.Context(), 16<<20); e != nil || time.Since(start) != (16<<20)*time.Second {
			t.Fatal(e, time.Since(start))
		}
		if e = m.pace["a"].wait(t.Context(), 1024); e != nil {
			t.Fatal(e)
		}
		time.Sleep(12 * time.Hour)
		start = time.Now()
		if e = m.pace["a"].wait(t.Context(), 1024); e != nil || time.Since(start) != 995*time.Millisecond {
			t.Fatal(e, time.Since(start))
		}
	})
}
