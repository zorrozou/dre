// Package raw preserves nonzero blocks independently of signature scanning.
// It observes only the authorized logical view. No device or output handles
// are passed here. The publisher writes and verifies all derived artifacts.
package raw

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"hash"
	"math"
	"strconv"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

const Version = "raw-blocks/1"
const (
	data = iota
	index
	partial
	mapping
	outputs
)
const (
	zero = outputs + iota
	gap
	withheld
)

var names = [outputs]string{c.RawDataFile, c.RawIndexFile, c.RawPartFile, c.RawMapFile}
var kinds = [...]string{data: "data", partial: "part", zero: "zero", gap: "gap", withheld: "withheld"}
var blank [65536]byte

func Valid(n int64) bool { return n >= 512 && n <= int64(len(blank)) && n&(n-1) == 0 }

type interval struct {
	c.Span
	kind int
	at   int64
}
type target struct {
	size   int64
	hash   hash.Hash
	digest string
}

type Plan struct {
	view    content.View
	summary c.RawSummary
	allow   bool
	out     [outputs]target
	spans   []interval
	bits    []byte
	replay  bool
}

func (p *Plan) Summary() c.RawSummary { return p.summary }

type Builder struct {
	*Plan
	pos, begin int64
	buf        []byte
	gaps       []c.Span
	pending    interval
	scratch    []byte
	maxSpans   int
	emit       func(int, []byte) error
	closed     bool
}

func New(v content.View, block int64, allow bool) (*Builder, error) {
	if v == nil || !Valid(block) {
		return nil, c.ErrRange
	}
	d := v.Descriptor()
	if !d.Read.Valid() || d.ID == "" {
		return nil, c.ErrRange
	}
	p := &Plan{view: v, summary: c.RawSummary{ViewID: d.ID, Region: d.Read, BlockSize: block}, allow: allow}
	for i := range p.out {
		p.out[i].hash = sha256.New()
	}
	return &Builder{Plan: p, pos: d.Read.Offset, begin: d.Read.Offset, buf: make([]byte, block), scratch: make([]byte, 0, 96), maxSpans: 1 << 18}, nil
}

func readable(p content.Piece) bool {
	if int64(len(p.Bytes)) != p.Length {
		return false
	}
	switch p.State {
	case c.Data:
		return true
	case c.Zero:
		for _, b := range p.Bytes {
			if b != 0 {
				return false
			}
		}
		return true
	default:
		return content.Reconstructed(p.Extent) || content.Decoded(p.Extent)
	}
}

// Add is called from the initial source fingerprint pass. Split reads on
// absolute block boundaries. A read window, RAID stripe or explicit gap
// can end anywhere inside a block.
func (b *Builder) Add(p content.Piece) error {
	if b.closed || p.Offset != b.pos || !b.summary.Region.Contains(p.Span) {
		return c.ErrRange
	}
	missing := p.State == c.Missing || p.State == c.Unreadable
	if missing && len(p.Bytes) != 0 || !missing && !readable(p) {
		return c.ErrIdentity
	}
	bs := b.summary.BlockSize
	for b.pos < p.End() {
		n := min(p.End()-b.pos, bs-b.pos%bs)
		if missing {
			if m := len(b.gaps); m > 0 && b.gaps[m-1].End() == b.pos {
				b.gaps[m-1].Length += n
			} else {
				b.gaps = append(b.gaps, c.Span{Offset: b.pos, Length: n})
			}
		} else {
			copy(b.buf[b.pos-b.begin:], p.Bytes[:n])
			p.Bytes = p.Bytes[n:]
		}
		b.pos += n
		if b.pos%bs == 0 || b.pos == b.summary.Region.End() {
			if e := b.block(); e != nil {
				return e
			}
			b.gaps = b.gaps[:0]
			b.begin = b.pos
		}
	}
	return nil
}

func (b *Builder) block() error {
	s := &b.summary
	s.Blocks++
	if len(b.gaps) == 0 {
		if n := b.pos - b.begin; bytes.Equal(b.buf[:n], blank[:n]) {
			s.Zero++
			return b.record(zero, b.begin, b.pos)
		}
		s.Stored++
		if e := b.write(index, idx(b.scratch, b.begin/s.BlockSize, s.DataBytes)); e != nil {
			return e
		}
		return b.record(data, b.begin, b.pos)
	}
	s.Incomplete++
	start := b.begin
	for _, loss := range b.gaps {
		if e := b.fragment(start, loss.Offset); e != nil {
			return e
		}
		if e := b.record(gap, loss.Offset, loss.End()); e != nil {
			return e
		}
		start = loss.End()
	}
	return b.fragment(start, b.pos)
}

func (b *Builder) fragment(start, end int64) error {
	if start == end {
		return nil
	}
	kind := withheld
	if bytes.Equal(b.buf[start-b.begin:end-b.begin], blank[:end-start]) {
		kind = zero
	} else if b.allow {
		kind = partial
	}
	return b.record(kind, start, end)
}

func (b *Builder) record(kind int, start, end int64) error {
	n := end - start
	if n <= 0 {
		return c.ErrCorrupt
	}
	at := int64(-1)
	switch kind {
	case data, partial:
		at = b.out[kind].size
		if e := b.write(kind, b.buf[start-b.begin:end-b.begin]); e != nil {
			return e
		}
		if kind == data {
			b.summary.DataBytes += n
		} else {
			b.summary.PartialBytes += n
		}
	case zero:
		b.summary.ZeroBytes += n
	case gap:
		b.summary.MissingBytes += n
	case withheld:
		b.summary.WithheldBytes += n
	}
	if b.pending.Length != 0 {
		if b.pending.End() != start {
			return c.ErrCorrupt
		}
		if kind == b.pending.kind {
			b.pending.Length += n
			return nil
		}
		if e := b.flush(); e != nil {
			return e
		}
	}
	b.pending = interval{Span: c.Span{Offset: start, Length: n}, kind: kind, at: at}
	return nil
}

func idx(buf []byte, block, offset int64) []byte {
	buf = strconv.AppendInt(buf[:0], block, 10)
	buf = strconv.AppendInt(append(buf, ' '), offset, 10)
	return append(buf, '\n')
}
func line(buf []byte, x interval) []byte {
	buf = append(buf[:0], kinds[x.kind]...)
	for _, v := range []int64{x.Offset, x.Length, x.at} {
		buf = strconv.AppendInt(append(buf, ' '), v, 10)
	}
	return append(buf, '\n')
}

func (b *Builder) write(kind int, v []byte) error {
	o := &b.out[kind]
	if int64(len(v)) > math.MaxInt64-o.size {
		return c.ErrRange
	}
	o.size += int64(len(v))
	if b.emit != nil {
		return b.emit(kind, v)
	}
	_, e := o.hash.Write(v)
	return e
}
func (b *Builder) flush() error {
	x := b.pending
	if x.Length == 0 {
		return nil
	}
	b.remember(x)
	return b.write(mapping, line(b.scratch, x))
}

func (b *Builder) Finish() (*Plan, error) {
	if b.closed || b.pos != b.summary.Region.End() || b.begin != b.pos {
		return nil, c.ErrRange
	}
	b.closed = true
	if e := b.flush(); e != nil {
		return nil, e
	}
	var written int64
	for i := range b.out {
		o := &b.out[i]
		if o.size > math.MaxInt64-written {
			return nil, c.ErrRange
		}
		written += o.size
		o.digest = hex.EncodeToString(o.hash.Sum(nil))
		o.hash = nil
	}
	s := &b.summary
	s.IndexBytes = b.out[index].size
	s.MapBytes = b.out[mapping].size
	if s.Blocks != s.Stored+s.Zero+s.Incomplete || s.DataBytes+s.PartialBytes+s.ZeroBytes+s.MissingBytes+s.WithheldBytes != s.Region.Length {
		return nil, c.ErrCorrupt
	}
	return b.Plan, nil
}
