package content

import (
	"context"
	"errors"
	c "github.com/zorrozou/dre/internal/contracts"
	"io"
)

// ErrGap stops sequential decoders. A hole does not terminate a valid member.
var ErrGap = errors.New("stream reaches unavailable bytes")

// Stream implements io.Reader and io.ByteReader. Position counts consumed bytes,
// independent of read-ahead. Any error after the last byte actually consumed
// is deferred, so a gap just past a member does not taint the member.
type Stream struct {
	ctx      context.Context
	view     View
	pos, end int64
	buf      []byte
	next     int
	after    error
}

func NewStream(ctx context.Context, v View, w c.Span) (*Stream, error) {
	if v == nil || !v.Descriptor().Read.Contains(w) {
		return nil, c.ErrRange
	}
	return &Stream{ctx: ctx, view: v, pos: w.Offset, end: w.End(), buf: make([]byte, 0, min(w.Length, 32<<10))}, nil
}
func (s *Stream) Position() int64 { return s.pos }
func (s *Stream) ready() error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	if s.next < len(s.buf) {
		return nil
	}
	if s.after != nil {
		return s.after
	}
	if s.pos == s.end {
		return io.EOF
	}
	s.next = 0
	s.buf = s.buf[:0]
	span := c.Span{Offset: s.pos, Length: min(s.end-s.pos, int64(cap(s.buf)))}
	s.after = s.view.Read(s.ctx, span, func(p Piece) error {
		if len(p.Bytes) == 0 {
			return ErrGap
		}
		if p.Offset != s.pos+int64(len(s.buf)) || int64(len(p.Bytes)) != p.Length || !span.Contains(p.Span) {
			return c.ErrCorrupt
		}
		s.buf = append(s.buf, p.Bytes...)
		return nil
	})
	if len(s.buf) == 0 {
		if s.after != nil {
			return s.after
		}
		return io.ErrNoProgress
	}
	return nil
}
func (s *Stream) Read(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	if e := s.ready(); e != nil {
		return 0, e
	}
	n := copy(b, s.buf[s.next:])
	s.next += n
	s.pos += int64(n)
	return n, nil
}
func (s *Stream) ReadByte() (byte, error) {
	if e := s.ready(); e != nil {
		return 0, e
	}
	b := s.buf[s.next]
	s.next++
	s.pos++
	return b, nil
}

// Exact returns ok=false for an unavailable or out-of-bounds range. Decode
// metadata in small windows. Large payloads must use View.Read instead.
func Exact(ctx context.Context, v View, off, n int64) (b []byte, ok bool, err error) {
	w := c.Span{Offset: off, Length: n}
	if n > 16<<20 {
		return nil, false, c.ErrRange
	}
	if !v.Descriptor().Read.Contains(w) {
		return nil, false, nil
	}
	b = make([]byte, 0, n)
	err = v.Read(ctx, w, func(p Piece) error {
		if len(p.Bytes) == 0 {
			return ErrGap
		}
		if p.Offset != off+int64(len(b)) || int64(len(p.Bytes)) != p.Length || !w.Contains(p.Span) {
			return c.ErrCorrupt
		}
		b = append(b, p.Bytes...)
		return nil
	})
	if errors.Is(err, ErrGap) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return b, int64(len(b)) == n, nil
}
