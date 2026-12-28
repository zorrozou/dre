package raw

import (
	"bufio"
	"context"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

type Artifact struct {
	ID, Name, Expected string
	Length             int64
	View               content.View
}

var ids = [outputs]string{"raw-data", "raw-index", "raw-parts", "raw-map"}

// The coverage map is published last. An interrupted job may not have all
// receipts yet. The map plus the job status, not a filename, signals completion.
func (p *Plan) Artifacts() []Artifact {
	out := make([]Artifact, 0, outputs)
	for i, f := range p.out {
		if i == partial && f.size == 0 {
			continue
		}
		out = append(out, Artifact{ID: ids[i], Name: names[i], Expected: f.digest, Length: f.size, View: artifactView{p, i}})
	}
	return out
}

type artifactView struct {
	plan *Plan
	kind int
}

func (a artifactView) Descriptor() c.ViewDescriptor {
	return c.ViewDescriptor{ID: ids[a.kind], Version: Version, Kind: "raw-export", Parents: []string{a.plan.summary.ViewID}, Read: c.Span{Length: a.plan.out[a.kind].size}}
}

type sink struct {
	ctx  context.Context
	id   string
	send func(content.Piece) error
	pos  int64
}

func (s *sink) Write(b []byte) (int, error) {
	if err := s.ctx.Err(); err != nil {
		return 0, err
	}
	n := int64(len(b))
	e := s.send(content.Piece{Extent: c.Extent{Span: c.Span{Offset: s.pos, Length: n}, State: c.Data, SourceID: s.id, Physical: s.pos}, Bytes: b})
	if e != nil {
		return 0, e
	}
	s.pos += n
	return len(b), nil
}

// The private publisher always requests a complete output. Never accept a
// caller-supplied subspan as a new source range or map it to adjacent bytes.
func (a artifactView) Read(ctx context.Context, w c.Span, emit func(content.Piece) error) error {
	if w != a.Descriptor().Read || emit == nil {
		return c.ErrRange
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	dst := &sink{ctx: ctx, id: ids[a.kind], send: emit}
	bw := bufio.NewWriterSize(dst, 65536)
	write := func(b []byte) error { _, e := bw.Write(b); return e }
	p := a.plan
	if p.replay || p.bits != nil && a.kind == data {
		b, e := New(p.view, p.summary.BlockSize, p.allow)
		if e != nil {
			return e
		}
		b.replay = true
		b.emit = func(i int, v []byte) error {
			if i == a.kind {
				return write(v)
			}
			return nil
		}
		if e = p.view.Read(ctx, p.summary.Region, b.Add); e != nil {
			return e
		}
		replay, e := b.Finish()
		if e != nil {
			return e
		}
		if replay.summary != p.summary {
			return c.ErrIdentity
		}
	} else if e := a.fromIntervals(ctx, write); e != nil {
		return e
	}
	if e := bw.Flush(); e != nil {
		return e
	}
	if dst.pos != w.Length {
		return c.ErrIdentity
	}
	return nil
}

func (a artifactView) fromIntervals(ctx context.Context, write func([]byte) error) error {
	p := a.plan
	scratch := make([]byte, 0, 96)
	bs := p.summary.BlockSize
	for x := range p.each {
		if e := ctx.Err(); e != nil {
			return e
		}
		switch a.kind {
		case mapping:
			if e := write(line(scratch, x)); e != nil {
				return e
			}
		case index:
			if x.kind != data {
				continue
			}
			for pos := x.Offset; pos < x.End(); {
				if e := write(idx(scratch, pos/bs, x.at+(pos-x.Offset))); e != nil {
					return e
				}
				pos += min(x.End()-pos, bs-pos%bs)
			}
		case data, partial:
			if a.kind != x.kind {
				continue
			}
			next := x.Offset
			e := p.view.Read(ctx, x.Span, func(piece content.Piece) error {
				if piece.Offset != next || !x.Span.Contains(piece.Span) || !readable(piece) {
					return c.ErrIdentity
				}
				next = piece.End()
				return write(piece.Bytes)
			})
			if e != nil {
				return e
			}
			if next != x.End() {
				return c.ErrIdentity
			}
		}
	}
	return nil
}
