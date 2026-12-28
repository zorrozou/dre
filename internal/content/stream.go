package content

import (
	"context"
	"errors"
	"io"

	c "github.com/zorrozou/dre/internal/contracts"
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
	probe    int64
}

func NewStream(ctx context.Context, v View, w c.Span) (*Stream, error) {
	if v == nil || !v.Descriptor().Read.Contains(w) {
		return nil, c.ErrRange
	}
	return &Stream{ctx: ctx, view: v, pos: w.Offset, end: w.End()}, nil
}

const streamWindow = 32 << 10

// NewProbingStream reduces unused input for small compressed members. Only
// split the first window of a direct source. A translated or decoded view
// may have to reconstruct whole units again on each small read.
func NewProbingStream(ctx context.Context, v View, w c.Span) (*Stream, error) {
	s, e := NewStream(ctx, v, w)
	if e != nil {
		return nil, e
	}
	if _, ok := v.(*Source); ok {
		s.probe = 128
	}
	return s, nil
}

// End the first four reads at 128, 1024, 8192 and 32768 relative to
// the member. Once warmed up, all windows align with ordinary streaming.
func (s *Stream) window() int64 {
	n := int64(streamWindow)
	if s.probe != 0 {
		n = s.probe
		switch n {
		case 128:
			s.probe = 1024 - 128
		case 1024 - 128:
			s.probe = 8192 - 1024
		case 8192 - 1024:
			s.probe = streamWindow - 8192
		default:
			s.probe = 0
		}
	}
	return min(n, s.end-s.pos)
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
	span := c.Span{Offset: s.pos, Length: s.window()}
	if int64(cap(s.buf)) < span.Length {
		s.buf = make([]byte, 0, span.Length)
	} else {
		s.buf = s.buf[:0]
	}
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
