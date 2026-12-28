package content

import (
	"bytes"
	"context"
	"errors"
	"io"
	"reflect"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

type probeAt struct {
	io.ReaderAt
	reads []c.Span
}

func (s *probeAt) ReadAt(b []byte, off int64) (int, error) {
	s.reads = append(s.reads, c.Span{Offset: off, Length: int64(len(b))})
	return s.ReaderAt.ReadAt(b, off)
}

func TestProbeWindows(t *testing.T) {
	const start = 49
	data := make([]byte, start+3*streamWindow+29)
	for i := range data {
		data[i] = byte(61 * i)
	}
	w := c.Span{Offset: start, Length: 3*streamWindow + 19}
	d := c.ViewDescriptor{ID: "data", Read: w}
	for _, fast := range []bool{false, true} {
		log := &probeAt{ReaderAt: bytes.NewReader(data)}
		v, e := NewSource(log, "probe", d, nil, 1<<16, 0)
		if e != nil {
			t.Fatal(e)
		}
		open := NewProbingStream
		sizes := []int64{128, 896, 7168, 24576, 32768, 32768, 19}
		if !fast {
			open = NewStream
			sizes = []int64{32768, 32768, 32768, 19}
		}
		if _, e = open(context.Background(), nil, w); !errors.Is(e, c.ErrRange) {
			t.Fatal(e)
		}
		if _, e = open(context.Background(), v, c.Span{Offset: 1, Length: 1}); !errors.Is(e, c.ErrRange) {
			t.Fatal(e)
		}
		ctx, cancel := context.WithCancel(context.Background())
		s, e := open(ctx, v, w)
		if e != nil {
			cancel()
			t.Fatal(e)
		}
		if n, e := s.Read(nil); n != 0 || e != nil || v.ReadBytes() != 0 {
			cancel()
			t.Fatal(n, e)
		}
		b, e := s.ReadByte()
		if e != nil || b != data[start] || v.ReadBytes() != sizes[0] {
			cancel()
			t.Fatal(b, e)
		}
		rest, e := io.ReadAll(s)
		cancel()
		if e != nil || !bytes.Equal(rest, data[start+1:w.End()]) || s.Position() != w.End() {
			t.Fatal(e)
		}
		if _, e = s.ReadByte(); !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
		var want []c.Span
		off := int64(start)
		for _, size := range sizes {
			want = append(want, c.Span{Offset: off, Length: size})
			off += size
		}
		if !reflect.DeepEqual(log.reads, want) {
			t.Fatal(log.reads, want)
		}
	}
}

// Exercise io.ByteReader as well as ordinary short reads. Use a fixed
// pattern, vary bounds, gap placement, charge and how the client consumes.
func FuzzProbeWindow(f *testing.F) {
	for _, n := range []uint16{1, 127, 128, 129, 1023, 1024, 1025, 8191, 8192, 8193, 32767, 32768, 32769, 65535} {
		f.Add(n, n, uint16(0), uint16(0))
		f.Add(n, n-1, n, uint16(11))
	}
	data := make([]byte, 1<<16)
	for i := range data {
		data[i] = byte(i*19 + i/31)
	}
	f.Fuzz(func(t *testing.T, n, gap, budget, step uint16) {
		if n == 0 {
			return
		}
		d := c.ViewDescriptor{ID: "fuzz", Read: c.Span{Length: int64(n)}}
		var gaps []c.Span
		if gap < n {
			gaps = []c.Span{{Offset: int64(gap), Length: 1}}
		}
		want := min(int64(n), int64(gap))
		last := io.EOF
		if gap < n {
			last = ErrGap
		}
		if budget != 0 && int64(budget) < want {
			want = int64(budget)
			last = c.ErrBudget
		}
		v, e := NewSource(bytes.NewReader(data), "t", d, gaps, 14321, int64(budget))
		if e != nil {
			t.Fatal(e)
		}
		s, e := NewProbingStream(context.Background(), v, d.Read)
		if e != nil {
			t.Fatal(e)
		}
		var b [8193]byte
		for {
			start := s.Position()
			k := 0
			if start%13 == 0 {
				b[0], e = s.ReadByte()
				if e == nil {
					k = 1
				}
			} else {
				k, e = s.Read(b[:min(8193, int(step)+257)])
			}
			if e != nil {
				if !errors.Is(e, last) || start != want || s.Position() != want || v.ReadBytes() != want {
					t.Fatal(e, last, start, want, v.ReadBytes())
				}
				return
			}
			if k < 1 || s.Position() != start+int64(k) || s.Position() > want || !bytes.Equal(b[:k], data[start:s.Position()]) {
				t.Fatal(start, k, s.Position(), want)
			}
		}
	})
}
