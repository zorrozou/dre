package lucene

import (
	"context"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"sort"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type head struct {
	pos, after, limit int64
	name              string
	info              c.FormatHeader
}

func readHead(ctx context.Context, v content.View, off, maxSize int64) (head, bool, error) {
	bounds := v.Descriptor().Read
	if !bounds.Valid() || off < bounds.Offset || off >= bounds.End() || maxSize < 25 {
		return head{}, false, c.ErrRange
	}
	end := off + min(maxSize, bounds.End()-off)
	prefix, ok, err := content.Exact(ctx, v, off, 5)
	if err != nil || !ok {
		return head{}, false, err
	}
	if binary.BigEndian.Uint32(prefix) != HeaderMagic || prefix[4] >= 128 {
		return head{}, false, nil
	}
	n := int64(prefix[4])
	if 9+n > end-off {
		return head{}, false, nil
	}
	data, ok, err := content.Exact(ctx, v, off+5, n+4)
	if err != nil || !ok {
		return head{}, false, err
	}
	for _, b := range data[:n] {
		if b >= 128 {
			return head{}, false, nil
		}
	}
	name := string(data[:n])
	return head{off, off + 9 + n, end, name, describe(name, int32(binary.BigEndian.Uint32(data[n:])))}, true, nil
}

func (h head) match(end int64, result, reason string) Match {
	return Match{End: end, Codec: h.name, Header: h.info, Result: result, Reason: reason}
}

func (h head) unbounded(bound int64) []Match {
	reason := "no complete footer within grant"
	if h.limit < bound {
		reason = "record search limit reached"
	}
	return []Match{h.match(h.after, "unbounded", reason)}
}

type badFooter struct {
	end    int64
	reason string
}
type dense struct {
	headers map[int64]head
	bound   int64
	index   *f.CRC32Index
	tails   []f.CRC32End
	bad     []badFooter
}

// Prepare is request-local. A resumed validation prepares only the remaining
// starts. Small sets stay on the streaming path to avoid indexing overhead.
func Prepare(ctx context.Context, v content.View, starts, footers []int64, q c.Request) (validate.Prepared, error) {
	if len(footers) <= maxTrailers && (len(starts) < 8 || len(footers) < 8) {
		return nil, nil
	}
	return prepare(ctx, v, starts, footers, q.MaxRecord)
}

func prepare(ctx context.Context, v content.View, starts, footers []int64, maxSize int64) (validate.Prepared, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if len(starts) > 400000 || len(footers) > 400000-len(starts) {
		return nil, c.ErrBudget
	}
	b := v.Descriptor().Read
	for _, points := range [][]int64{starts, footers} {
		for i, pos := range points {
			if pos < b.Offset || pos >= b.End() || i > 0 && points[i-1] >= pos {
				return nil, c.ErrCorrupt
			}
		}
	}
	a := &dense{bound: b.End(), headers: make(map[int64]head)}
	// Only examine a footer if it falls inside at least one eligible record.
	// Difference counts avoid enumerating every header / footer pair.
	counts := make([]int, len(footers)+1)
	for _, pos := range starts {
		h, ok, e := readHead(ctx, v, pos, maxSize)
		if e != nil {
			return nil, e
		}
		if !ok {
			continue
		}
		a.headers[pos] = h
		if h.limit-h.after < 16 {
			continue
		}
		lo := sort.Search(len(footers), func(i int) bool { return footers[i] >= h.after })
		hi := sort.Search(len(footers), func(i int) bool { return footers[i] > h.limit-16 })
		if lo >= hi {
			continue
		}
		counts[lo]++
		counts[hi]--
	}
	active := 0
	for i, pos := range footers {
		active += counts[i]
		if active == 0 {
			continue
		}
		data, ok, e := content.Exact(ctx, v, pos, 16)
		if e != nil {
			return nil, e
		}
		if !ok || binary.BigEndian.Uint32(data) != FooterMagic {
			continue
		}
		switch {
		case binary.BigEndian.Uint32(data[4:]) != 0:
			a.bad = append(a.bad, badFooter{pos + 16, "unsupported footer algorithm"})
		case binary.BigEndian.Uint32(data[8:]) != 0:
			a.bad = append(a.bad, badFooter{pos + 16, "CRC32 upper word is nonzero"})
		default:
			a.tails = append(a.tails, f.CRC32End{End: pos + 8, Expected: binary.BigEndian.Uint32(data[12:])})
		}
	}
	if t := a.tails; len(t) > 0 {
		// An unsupported or truncated footer must not extend a checksum
		// read. Include only heads that have a structurally valid tail.
		windows := make([]c.Span, 0, len(a.headers))
		for _, pos := range starts {
			h, ok := a.headers[pos]
			if !ok || h.limit-h.after < 16 {
				continue
			}
			hi := sort.Search(len(t), func(i int) bool { return t[i].End > h.limit-8 })
			if hi > 0 && t[hi-1].End >= h.after+8 {
				windows = append(windows, c.Span{Offset: pos, Length: t[hi-1].End - pos})
			}
		}
		var e error
		a.index, e = f.IndexCRC32(ctx, v, crc32.IEEE, windows, a.tails)
		if e != nil {
			return nil, e
		}
	}
	return a.check, nil
}

func (a *dense) check(ctx context.Context, off int64) ([]Match, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	h, ok := a.headers[off]
	if !ok {
		return nil, nil
	}
	if h.limit-h.after < 16 {
		return h.unbounded(a.bound), nil
	}
	t := a.tails
	lo := sort.Search(len(t), func(j int) bool { return t[j].End >= h.after+8 })
	hi := sort.Search(len(t), func(j int) bool { return t[j].End > h.limit-8 })
	var failed *badFooter
	i := sort.Search(len(a.bad), func(j int) bool { return a.bad[j].end >= h.after+16 })
	if i < len(a.bad) && a.bad[i].end <= h.limit {
		failed = &a.bad[i]
	}
	var out []Match
	if lo < hi {
		w := c.Span{Offset: off, Length: t[hi-1].End - off}
		found, e := a.index.Matches(w, h.after+8, 0, maxTrailers)
		if e != nil {
			return nil, e
		}
		for _, end := range found.Ends {
			out = append(out, h.match(end+8, "passed", "CRC32 matches the codec envelope"))
		}
		if len(out) > 0 {
			return out, nil
		}
		firstMissing := hi
		if found.FirstGap != nil {
			firstMissing = lo + sort.Search(hi-lo, func(j int) bool { return t[lo+j].End > found.FirstGap.Offset })
		}
		if lo < firstMissing && (failed == nil || t[lo].End+8 < failed.end) {
			failed = &badFooter{t[lo].End + 8, "CRC32 mismatch"}
		}
		if hi-firstMissing > maxTrailers {
			return nil, fmt.Errorf("%w: too many unevaluable Lucene trailers", c.ErrBudget)
		}
		for _, tail := range t[firstMissing:hi] {
			out = append(out, h.match(tail.End+8, "unknown", "unreadable bytes prevent checksum verification"))
		}
	}
	if failed != nil {
		return append([]Match{h.match(failed.end, "failed", failed.reason)}, out...), nil
	}
	if len(out) > 0 {
		return out, nil
	}
	return h.unbounded(a.bound), nil
}
