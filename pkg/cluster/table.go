// Package cluster implements bounded packed tables, allocation chains and
// conversion to file ranges. It does not assign on-disk sentinel values or
// infer ownership. Those decisions depend on the filesystem and version.
package cluster

import (
	"context"
	"sync"

	"github.com/zorrozou/dre/internal/content"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Order defines both the bit order within a byte and the significance of
// successive bits. Width need not be byte aligned.
type Order uint8

const (
	LSB0 Order = iota + 1
	MSB0
)
const pageBytes = 4096

type Table struct {
	src   f.View
	area  f.Span
	width uint64
	order Order
	mu    sync.Mutex
	page  f.Span
	data  [pageBytes]byte
	valid [pageBytes]bool
}

// NewTable binds one immutable view. Its page cache never reads outside area.
func NewTable(src f.View, area f.Span, width int, order Order) (*Table, error) {
	if src == nil || !src.Descriptor().Read.Contains(area) || width < 1 || width > 64 || (order != LSB0 && order != MSB0) {
		return nil, f.ErrRange
	}
	return &Table{src: src, area: area, width: uint64(width), order: order}, nil
}

// Field returns the member-view bytes required for index and the number of
// leading bits to ignore in the first byte in table bit order.
func (t *Table) Field(index uint64) (f.Span, int, error) {
	if t == nil || t.width == 0 || index/8 > uint64(t.area.Length)/t.width {
		return f.Span{}, 0, f.ErrRange
	}
	// Split up the product; the bit offset itself can exceed uint64.
	lead := (index % 8) * t.width
	offset := index/8*t.width + lead/8
	skip := lead % 8
	length := (skip + t.width + 7) / 8
	if offset >= uint64(t.area.Length) || length > uint64(t.area.Length)-offset {
		return f.Span{}, 0, f.ErrRange
	}
	return f.Span{Offset: t.area.Offset + int64(offset), Length: int64(length)}, int(skip), nil
}

// load records holes per byte. A single missing byte must not erase every
// unaffected allocation decision in the same cache page.
func (t *Table) load(ctx context.Context, off int64) error {
	first := t.area.Offset + ((off-t.area.Offset)/pageBytes)*pageBytes
	w := f.Span{Offset: first, Length: min(pageBytes, t.area.End()-first)}
	t.page = f.Span{}
	clear(t.valid[:])
	pos := first
	err := t.src.Read(ctx, w, func(p f.Piece) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		if pos != p.Offset || !w.Contains(p.Span) {
			return f.ErrCorrupt
		}
		i := pos - first
		pos = p.End()
		if p.State != f.Data && p.State != f.Zero && !content.Reconstructed(p.Extent) && !content.Decoded(p.Extent) {
			return nil
		}
		if p.Length != int64(len(p.Bytes)) {
			return f.ErrCorrupt
		}
		copy(t.data[i:i+p.Length], p.Bytes)
		for j := i; j < i+p.Length; j++ {
			t.valid[j] = true
		}
		return nil
	})
	if err != nil {
		return err
	}
	if pos != w.End() {
		return f.ErrCorrupt
	}
	t.page = w
	return nil
}

// At returns ErrGap if a required byte is unknown. No zero or candidate
// value is inferred from partial input. Calls are safe across goroutines.
func (t *Table) At(ctx context.Context, index uint64) (uint64, error) {
	w, skip, err := t.Field(index)
	if err != nil {
		return 0, err
	}
	if err = ctx.Err(); err != nil {
		return 0, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if err = ctx.Err(); err != nil {
		return 0, err
	}
	var b [9]byte
	for i := int64(0); i < w.Length; i++ {
		pos := w.Offset + i
		if pos < t.page.Offset || pos >= t.page.End() {
			if err = t.load(ctx, pos); err != nil {
				return 0, err
			}
		}
		at := pos - t.page.Offset
		if !t.valid[at] {
			return 0, f.ErrGap
		}
		b[i] = t.data[at]
	}
	return ExtractBits(b[:w.Length], uint64(skip), int(t.width), t.order)
}

// ExtractBits reads one fixed or variable-width field from a complete,
// already checked record. Bit numbering and significance follow Table.
// It never consumes the next record to complete a truncated field.
func ExtractBits(record []byte, start uint64, width int, order Order) (uint64, error) {
	if width < 1 || width > 64 || order != LSB0 && order != MSB0 || start/8 >= uint64(len(record)) {
		return 0, f.ErrRange
	}
	base, skip := int(start/8), int(start%8)
	n := (skip + width + 7) / 8
	if n > len(record)-base {
		return 0, f.ErrRange
	}
	b := record[base : base+n]
	var v uint64
	if order == LSB0 {
		for i := n - 1; i >= 0; i-- {
			v = v<<8 | uint64(b[i])
		}
		// A nonaligned 57..63-bit entry may occupy nine bytes.
		v >>= skip
		if n == 9 {
			v |= uint64(b[8]) << (64 - skip)
		}
		return v & ((uint64(1) << width) - 1), nil
	}
	for i := skip; i < skip+width; i++ {
		v = v<<1 | uint64(b[i/8]>>(7-i%8)&1)
	}
	return v, nil
}
