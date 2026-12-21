package ext4

import (
	"context"
	"fmt"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

var _ f.BlockProber = Driver{}

func (Driver) BlockSizes() []int64 {
	return []int64{1024, 2048, 4096, 8192, 16384, 32768, 65536}
}

func (Driver) ProbeBlocks(ctx context.Context, v f.Volume, opts f.BlockOptions) ([]f.BlockEvidence, error) {
	if len(opts.Sizes) < 1 || len(opts.Sizes) > 7 || opts.MaxCandidates < 1 || opts.MaxCandidates > 100000 || opts.MaxRecord < 25 {
		return nil, f.ErrRange
	}
	m, e := v.Single()
	if e != nil {
		return nil, e
	}
	layouts, e := collectLayouts(ctx, m, opts.Sizes)
	if e != nil {
		return nil, e
	}
	var result []f.BlockEvidence
	keys, candidates, remaining := 8<<20, opts.MaxCandidates, int64(4<<30)
	for _, l := range layouts {
		if e = ctx.Err(); e != nil {
			return nil, e
		}
		p := f.Probe{VolumeID: fmt.Sprintf("prior-ext4-%d", l.block), BlockSize: l.block, Matched: true}
		limits := f.PriorOptions{BlockSize: l.block, MaxRecord: opts.MaxRecord, MaxCandidates: candidates}
		s := newRawSearch(v, m, p, limits, l)
		s.keys, s.remaining = keys, remaining
		s.survey = true
		if e = s.scanTrees(ctx, false); e != nil {
			return nil, e
		}
		result = append(result, f.BlockEvidence{
			BlockSize: l.block, ReadablePages: l.blocks - l.missing, MissingPages: l.missing, TrailingBytes: l.tail, Markers: l.markers,
			Pages: len(l.nodes), Roots: len(l.roots), Rejected: s.invalid, CheckedRoots: s.positive, Hits: len(s.objects),
			MultipleEnds: s.ambiguous, Limited: s.limited, Unavailable: s.unavailable, CheckedBytes: remaining - s.remaining,
			Basis: "complete prior extent subtree at logical zero and Lucene header, footer and CRC32", Examples: s.examples,
		})
		keys, remaining = s.keys, s.remaining
		candidates -= len(s.objects)
	}
	return result, ctx.Err()
}
