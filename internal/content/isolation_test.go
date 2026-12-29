package content_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"testing"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

type rangeFailure struct {
	t                         *testing.T
	grant                     c.Span
	gaps                      []c.Span
	bad                       func(int64) bool
	calls, failures, returned int64
}

var errMedia = errors.New("synthetic range intersects unreadable sector")

func (r *rangeFailure) ReadAt(dst []byte, pos int64) (int, error) {
	w := c.Span{Offset: pos, Length: int64(len(dst))}
	if !r.grant.Contains(w) {
		r.t.Fatal("outside grant", w)
	}
	for _, gap := range r.gaps {
		if w.Offset < gap.End() && gap.Offset < w.End() {
			r.t.Fatal("declared gap read", w, gap)
		}
	}
	r.calls++
	for sector := pos / 512; sector <= (w.End()-1)/512; sector++ {
		if r.bad(sector) {
			r.failures++
			for i := range dst {
				dst[i] = 0xff
			}
			return 0, errMedia
		}
	}
	for i := range dst {
		dst[i] = sampleByte(pos + int64(i))
	}
	r.returned += w.Length
	return len(dst), nil
}
func sampleByte(at int64) byte { return byte(at*23 + at/83 + 7) }

func TestIsolationExamples(t *testing.T) {
	const size = 1 << 20
	for _, bad := range []int64{0, 1, 1024, 2047, -1, -2} {
		r := &rangeFailure{t: t, grant: c.Span{Length: size}, bad: func(s int64) bool { return s == bad || bad == -2 }}
		source, e := content.NewSource(r, "input", c.ViewDescriptor{ID: "source", Read: r.grant}, nil, size, 0)
		if e != nil {
			t.Fatal(e)
		}
		var at, readable, missing int64
		e = source.Read(context.Background(), r.grant, func(p content.Piece) error {
			if p.Offset != at || p.Physical != at || p.SourceID != "input" || !p.Span.Valid() {
				t.Fatal(p.Extent, at)
			}
			at = p.End()
			if p.State == c.Data {
				for i, b := range p.Bytes {
					if b != sampleByte(p.Offset+int64(i)) {
						t.Fatal("wrong content")
					}
				}
				readable += p.Length
			} else if p.State == c.Unreadable && len(p.Bytes) == 0 {
				missing += p.Length
			} else {
				t.Fatal(p.Extent)
			}
			return nil
		})
		if e != nil || readable+missing != size || at != size || r.returned != readable || source.ReadBytes() != readable {
			t.Fatal(e, readable, missing, at)
		}
		fmt.Println("IO01a case", bad, readable, missing, r.calls, r.failures)
		switch bad {
		case -1:
			if missing != 0 || r.calls != 1 {
				t.Fatal("healthy range split")
			}
		case -2:
			if missing != size || r.calls > 2060 {
				t.Fatal("dense fault retry bound", r.calls)
			}
		default:
			if missing != 512 || r.calls > 25 {
				t.Fatal("isolated sector", bad, missing, r.calls)
			}
		}
	}
}

func checkIsolation(t *testing.T, start, length, chunk int64, pattern uint32, gap bool) {
	t.Helper()
	w := c.Span{Offset: start, Length: length}
	var holes []c.Span
	if gap && length > 8 {
		holes = []c.Span{{Offset: start + length/3, Length: 1 + length/16}}
	}
	bad := func(s int64) bool { return pattern&(1<<uint(s&31)) != 0 }
	r := &rangeFailure{t: t, grant: w, gaps: holes, bad: bad}
	source, e := content.NewSource(r, "member", c.ViewDescriptor{ID: "source", Read: w}, holes, chunk, 0)
	if e != nil {
		t.Fatal(e)
	}
	at := start
	e = source.Read(context.Background(), w, func(p content.Piece) error {
		if p.Offset != at || p.Physical != at || p.SourceID != "member" || !w.Contains(p.Span) {
			t.Fatal("discontinuity", p.Extent, at)
		}
		if p.State == c.Data && int64(len(p.Bytes)) != p.Length || p.State != c.Data && len(p.Bytes) != 0 {
			t.Fatal("payload", p.Extent, len(p.Bytes))
		}
		for i := int64(0); i < p.Length; i++ {
			pos := at + i
			expected := c.Data
			switch {
			case len(holes) > 0 && holes[0].Offset <= pos && pos < holes[0].End():
				expected = c.Missing
			case bad(pos / 512):
				expected = c.Unreadable
			}
			if p.State != expected {
				t.Fatal("status", pos, expected, p.Extent)
			}
			if expected == c.Data && p.Bytes[i] != sampleByte(pos) {
				t.Fatal("changed bytes", pos)
			}
		}
		at = p.End()
		return nil
	})
	if e != nil || at != w.End() || source.ReadBytes() != r.returned || r.calls > 2*length {
		t.Fatal("read", e, at, w, r.calls, r.returned)
	}
}

func TestIsolationSelection(t *testing.T) {
	count := 0
	for _, length := range []int64{1, 511, 512, 513, 4931, 16393} {
		for _, chunk := range []int64{17, 511, 512, 513, 4096, 16384} {
			for _, start := range []int64{0, 17, 511, 3<<40 + 63, math.MaxInt64 - length} {
				for _, pattern := range []uint32{0, 1, 0xffff, 0xaaaaaaaa, 0x81000001, 0xffffffff} {
					for _, gap := range []bool{false, true} {
						checkIsolation(t, start, length, chunk, pattern, gap)
						count++
					}
				}
			}
		}
	}
	fmt.Println("IO01a combinations", count)
}

func FuzzSourceIsolation(f *testing.F) {
	f.Add(uint64(31), uint16(8192), uint16(1357), uint32(0xbad), true)
	f.Add(uint64(math.MaxInt64-1024), uint16(633), uint16(902), uint32(6), false)
	f.Fuzz(func(t *testing.T, raw uint64, l, sz uint16, bad uint32, gap bool) {
		n := 1 + int64(l%8192)
		at := int64(raw % uint64(math.MaxInt64-n+1))
		checkIsolation(t, at, n, int64(sz)+1, bad, gap)
	})
}

type readerFunc func([]byte, int64) (int, error)

func (r readerFunc) ReadAt(b []byte, off int64) (int, error) { return r(b, off) }

func TestIsolationControl(t *testing.T) {
	w := c.Span{Offset: 7, Length: 4096}
	for _, mode := range []string{"budget", "cancel", "context", "deadline", "callback", "eof", "short", "progress", "nil", "invalid", "negative", "one-shot"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			calls := 0
			end := w.Offset
			var limit, bytes, gaps int64
			if mode == "budget" {
				limit = 1600
			}
			sentinel := errors.New("stop")
			reader := readerFunc(func(b []byte, at int64) (int, error) {
				calls++
				if at != end || !w.Contains(c.Span{Offset: at, Length: int64(len(b))}) {
					t.Fatal("bounds", at, end, len(b))
				}
				if calls == 1 {
					switch mode {
					case "context":
						return 0, fmt.Errorf("stopped: %w", context.Canceled)
					case "deadline":
						return 0, context.DeadlineExceeded
					case "cancel":
						cancel()
						return 0, errMedia
					case "eof":
						return 0, io.EOF
					case "progress":
						return 0, nil
					case "invalid":
						return len(b) + 1, nil
					case "negative":
						return -1, errMedia
					}
				}
				n := len(b)
				if mode == "short" && n > 11 {
					n = 11
				}
				if mode == "one-shot" && calls == 1 || mode != "one-shot" && at < 1536 && at+int64(n) > 1024 {
					return 0, errMedia
				}
				for i := 0; i < n; i++ {
					b[i] = sampleByte(at + int64(i))
				}
				if n < len(b) {
					return n, io.ErrUnexpectedEOF
				}
				return n, nil
			})
			s, err := content.NewSource(reader, "id", c.ViewDescriptor{ID: "src", Read: w}, nil, 4096, limit)
			if err != nil {
				t.Fatal(err)
			}
			consume := func(p content.Piece) error {
				if p.Offset != end || p.Physical != end || !w.Contains(p.Span) {
					t.Fatal("position", p.Extent, end)
				}
				end = p.End()
				if p.State == c.Data {
					bytes += p.Length
					for i, v := range p.Bytes {
						if v != sampleByte(p.Offset+int64(i)) {
							t.Fatal("bad prefix", p.Extent)
						}
					}
				} else {
					if p.State != c.Unreadable || len(p.Bytes) != 0 {
						t.Fatal("unexpected state", p.Extent)
					}
					if mode != "eof" && (p.Offset < 1024 || p.End() > 1536) {
						t.Fatal("unrelated loss", p.Extent)
					}
					gaps += p.Length
				}
				if mode == "callback" {
					return sentinel
				}
				return nil
			}
			if mode == "nil" {
				consume = nil
			}
			err = s.Read(ctx, w, consume)
			charged := bytes
			if mode == "invalid" || mode == "negative" {
				// An impossible count gives no trustworthy refund. Retain the reservation,
				// return the error and never deliver bytes from this call.
				charged = w.Length
				if bytes != 0 || end != w.Offset {
					t.Fatal("malformed read was emitted")
				}
			}
			if s.ReadBytes() != charged {
				t.Fatal("meter", s.ReadBytes(), charged)
			}
			switch mode {
			case "nil":
				if calls != 0 || !errors.Is(err, c.ErrRange) {
					t.Fatal(calls, err)
				}
			case "invalid", "negative":
				if calls != 1 || err == nil {
					t.Fatal(calls, err)
				}
			case "progress":
				if calls != 1 || !errors.Is(err, io.ErrNoProgress) {
					t.Fatal(calls, err)
				}
			case "context", "cancel":
				if calls != 1 || !errors.Is(err, context.Canceled) || end != w.Offset {
					t.Fatal(calls, err, end)
				}
			case "deadline":
				if calls != 1 || !errors.Is(err, context.DeadlineExceeded) {
					t.Fatal(calls, err)
				}
			case "callback":
				if !errors.Is(err, sentinel) || bytes == 0 || gaps != 0 {
					t.Fatal(calls, err)
				}
			case "budget":
				if !errors.Is(err, c.ErrBudget) || bytes != limit || gaps != 512 {
					t.Fatal(err, bytes, gaps)
				}
			case "short":
				if err != nil || bytes != w.Length-512 || gaps != 512 || end != w.End() {
					t.Fatal(err, bytes, gaps)
				}
			case "eof":
				if err != nil || calls != 1 || gaps != w.Length || bytes != 0 {
					t.Fatal(err, calls, gaps, bytes)
				}
			case "one-shot":
				if err != nil || bytes != w.Length || gaps != 0 || calls != 3 {
					t.Fatal(err, bytes, gaps, calls)
				}
			}
		})
	}
}
