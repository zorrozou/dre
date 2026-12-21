package history

import (
	"bytes"
	"context"
	"sort"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Patch is a verified byte range within one logical metadata buffer. The
// driver determines the identity, size and commit of the containing page.
type Patch struct {
	At     Stamp
	Offset int64
	Data   []byte
}

// Buffer is the portion of one metadata page proven at exactly one commit.
// Gaps have no value. There is no fallback to the current disk or an older
// commit. Never install a partial buffer as a complete page in an Index.
type Buffer struct {
	at    Stamp
	size  int64
	parts []Patch
}

// NewBuffer requires disjoint nonempty patches and copies all input bytes.
// No memory is reserved for gaps.
func NewBuffer(ctx context.Context, at Stamp, size int64, parts []Patch) (*Buffer, error) {
	if ctx == nil || size <= 0 || at.Timeline == "" || !f.ValidText(at.Timeline, 256) || len(parts) == 0 {
		return nil, f.ErrRange
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if size > 16<<20 || len(parts) > 8192 {
		return nil, f.ErrBudget
	}
	sorted := append([]Patch(nil), parts...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Offset < sorted[j].Offset })
	var end int64
	for i, p := range sorted {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		if p.At != at {
			return nil, f.ErrCorrupt
		}
		w := f.Span{Offset: p.Offset, Length: int64(len(p.Data))}
		if !(f.Span{Length: size}).Contains(w) {
			return nil, f.ErrRange
		}
		if p.Offset < end {
			return nil, f.ErrCorrupt
		}
		sorted[i].Data = bytes.Clone(p.Data)
		end = w.End()
	}
	return &Buffer{at: at, size: size, parts: sorted}, nil
}

func (b *Buffer) Stamp() Stamp { return b.at }
func (b *Buffer) Size() int64  { return b.size }

// Read returns a detached field or ErrGap, never a partial value. Adjacent
// pieces can satisfy one field, including fields crossing a bitmap boundary.
func (b *Buffer) Read(ctx context.Context, w f.Span) ([]byte, error) {
	if ctx == nil || b == nil || !(f.Span{Length: b.size}).Contains(w) {
		return nil, f.ErrRange
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	first := sort.Search(len(b.parts), func(i int) bool {
		return b.parts[i].Offset+int64(len(b.parts[i].Data)) > w.Offset
	})
	last, covered := first, w.Offset
	for covered < w.End() {
		if last >= len(b.parts) || b.parts[last].Offset > covered {
			return nil, f.ErrGap
		}
		p := b.parts[last]
		covered = p.Offset + int64(len(p.Data))
		last++
	}
	out := make([]byte, w.Length)
	for _, p := range b.parts[first:last] {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		start := max(p.Offset, w.Offset)
		copy(out[start-w.Offset:], p.Data[start-p.Offset:])
	}
	return out, nil
}
