package carve

import (
	"crypto/sha256"
	"encoding/binary"
	"hash"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

// A region consists of complete discovery batches, except at the end.
// Bound proof size independently of the size of a disk. The maximum
// binary table is one MiB, stored only when an index is completed.
const (
	BatchBytes = 4 << 20
	maxRegions = c.MaxIndexedRegions
	maxLiteral = 256
)

func RegionLayout(w c.Span) (width int64, count int) {
	if !w.Valid() {
		return 0, 0
	}
	width = BatchBytes
	for (w.Length-1)/width >= maxRegions {
		width *= 2
	}
	return width, int(1 + (w.Length-1)/width)
}

// Hash body bytes and the normalized loss map separately. Splitting one
// loss into multiple calls or changing read width cannot change a proof.
type regionHash struct {
	body, gaps    hash.Hash
	span, pending c.Span
}

func encodeSpan(w c.Span) [16]byte {
	var a [16]byte
	binary.BigEndian.PutUint64(a[:8], uint64(w.Offset))
	binary.BigEndian.PutUint64(a[8:], uint64(w.Length))
	return a
}
func (r *regionHash) flush() {
	if r.pending.Length == 0 {
		return
	}
	w := encodeSpan(r.pending)
	r.gaps.Write(w[:])
	r.pending = c.Span{}
}
func (r *regionHash) add(p content.Piece, at, n int64) {
	if len(p.Bytes) == 0 {
		if r.pending.Length == 0 {
			r.pending.Offset = at
		}
		r.pending.Length += n
		return
	}
	r.flush()
	r.body.Write(p.Bytes[at-p.Offset : at-p.Offset+n])
}
func (r *regionHash) appendTo(dst []byte) []byte {
	r.flush()
	w := encodeSpan(r.span)
	h := sha256.New()
	h.Write([]byte("dre/discovery-region/1\x00"))
	h.Write(w[:])
	h.Write(r.body.Sum(nil))
	h.Write(r.gaps.Sum(nil))
	return h.Sum(dst)
}

// RegionBuilder consumes the data fingerprint stream, never issuing a
// read. At most two regions are active. Also bind the right lookahead a
// signature crossing a region boundary could inspect, including gaps.
type RegionBuilder struct {
	bound             c.Span
	at, width, end    int64
	current, previous *regionHash
	sums              []byte
}

func NewRegionBuilder(w c.Span) (*RegionBuilder, error) {
	size, count := RegionLayout(w)
	if count == 0 {
		return nil, c.ErrRange
	}
	return &RegionBuilder{bound: w, at: w.Offset, width: size, sums: make([]byte, 0, count*sha256.Size)}, nil
}

func (b *RegionBuilder) Add(p content.Piece) error {
	if !b.bound.Contains(p.Span) || p.Offset != b.at {
		return c.ErrCorrupt
	}
	ok, e := content.Observed(p)
	if e != nil || !ok && len(p.Bytes) != 0 {
		return c.ErrCorrupt
	}
	for b.at < p.End() {
		if b.current == nil {
			n := min(b.width, b.bound.End()-b.at)
			b.end = b.at + n
			w := c.Span{Offset: b.at, Length: n + min(int64(maxLiteral-1), b.bound.End()-b.end)}
			b.current = &regionHash{body: sha256.New(), gaps: sha256.New(), span: w}
		}
		end := min(p.End(), b.end)
		if r := b.previous; r != nil {
			r.add(p, b.at, min(end, r.span.End())-b.at)
			if end >= r.span.End() {
				b.sums = r.appendTo(b.sums)
				b.previous = nil
			}
		}
		b.current.add(p, b.at, end-b.at)
		b.at = end
		if b.at == b.end {
			if b.at == b.bound.End() {
				b.sums = b.current.appendTo(b.sums)
			} else {
				b.previous = b.current
			}
			b.current = nil
		}
	}
	return nil
}

func (b *RegionBuilder) Finish() ([]byte, error) {
	_, n := RegionLayout(b.bound)
	if b.at != b.bound.End() || b.previous != nil || b.current != nil || len(b.sums) != n*sha256.Size {
		return nil, c.ErrCorrupt
	}
	return b.sums, nil
}
