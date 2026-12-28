package raw

import c "github.com/zorrozou/dre/internal/contracts"

// Dense alternation can make a run list larger than a block bitmap.
// One bit per authorized block is enough to reconstruct both indexes if
// there are no losses. The bound allows up to 1 TiB at 4 KiB per block.
// Larger or damaged inputs keep the bounded streaming fallback.
const bitmapLimit = 32 << 20

func (b *Builder) remember(x interval) {
	if b.replay {
		return
	}
	if b.bits == nil && len(b.spans) < b.maxSpans {
		b.spans = append(b.spans, x)
		return
	}
	s := b.summary
	count := (s.Region.End()-1)/s.BlockSize - s.Region.Offset/s.BlockSize + 1
	if s.Incomplete != 0 || (count+7)/8 > bitmapLimit {
		b.replay = true
		b.bits = nil
		b.spans = nil
		return
	}
	if b.bits == nil {
		b.bits = make([]byte, (count+7)/8)
		for _, v := range b.spans {
			b.mark(v)
		}
		b.spans = nil
	}
	b.mark(x)
}
func (p *Plan) mark(x interval) {
	if x.kind != data {
		return
	}
	bs := p.summary.BlockSize
	first := p.summary.Region.Offset / bs
	from, to := x.Offset/bs-first, (x.End()-1)/bs-first
	for i := from; i <= to; i++ {
		p.bits[i/8] |= 1 << uint(i%8)
	}
}

func (p *Plan) each(yield func(interval) bool) {
	if p.bits == nil {
		for _, x := range p.spans {
			if !yield(x) {
				return
			}
		}
		return
	}
	s := p.summary
	start := s.Region.Offset
	var out int64
	for i := int64(0); i < s.Blocks; {
		set := p.bits[i/8]&(1<<uint(i%8)) != 0
		end := start
		for i < s.Blocks && (p.bits[i/8]&(1<<uint(i%8)) != 0) == set {
			end += min(s.Region.End()-end, s.BlockSize-end%s.BlockSize)
			i++
		}
		x := interval{Span: c.Span{Offset: start, Length: end - start}, kind: zero, at: -1}
		if set {
			x.kind = data
			x.at = out
			out += x.Length
		}
		if !yield(x) {
			return
		}
		start = end
	}
}
