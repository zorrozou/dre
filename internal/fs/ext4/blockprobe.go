package ext4

import (
	"context"
	"fmt"
	"slices"
	"strings"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

var _ f.BlockFormatProber = Driver{}

func (Driver) BlockFormats() []string { return []string{"gzip", "lucene", "zip"} }

func surveyFormat(name string) (priorFormat, bool) {
	switch name {
	case "gzip":
		return priorGZIP, true
	case "lucene":
		return priorLucene, true
	case "zip":
		return priorZIP, true
	}
	return 0, false
}

func (Driver) BlockSizes() []int64 {
	return []int64{1024, 2048, 4096, 8192, 16384, 32768, 65536}
}

func (Driver) ProbeBlocks(ctx context.Context, v f.Volume, opts f.BlockOptions) ([]f.BlockEvidence, error) {
	if len(opts.Sizes) < 1 || len(opts.Sizes) > 7 || opts.MaxCandidates < 1 || opts.MaxCandidates > 100000 || opts.MaxRecord < 25 {
		return nil, f.ErrRange
	}
	basis := "complete prior extent subtree at logical zero and Lucene header, footer and CRC32"
	if len(opts.Formats) != 0 {
		if len(opts.Formats) > 3 || opts.MaxExpanded < 1 {
			return nil, f.ErrRange
		}
		for i, name := range opts.Formats {
			if _, ok := surveyFormat(name); !ok || i > 0 && name <= opts.Formats[i-1] {
				return nil, f.ErrRange
			}
		}
		basis = "complete prior extent subtree at logical zero, verified prefixes by format: " + strings.Join(opts.Formats, ", ")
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
	archiveBudget := newArchiveAllowance()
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
		s.options.MaxExpanded = opts.MaxExpanded
		for _, name := range opts.Formats {
			s.formats = append(s.formats, f.BlockFormatEvidence{Format: name})
		}
		s.archiveBudget = archiveBudget

		if e = s.scanTrees(ctx, false); e != nil {
			return nil, e
		}
		for _, o := range s.objects {
			s.shortArchive.cover(o.Runs)
		}
		s.unavailable += len(s.shortArchive)
		archiveBudget = s.archiveBudget

		result = append(result, f.BlockEvidence{
			Formats:   slices.Clone(s.formats),
			BlockSize: l.block, ReadablePages: l.blocks - l.missing, MissingPages: l.missing, TrailingBytes: l.tail, Markers: l.markers,
			Pages: len(l.nodes), Roots: len(l.roots), Rejected: s.invalid, CheckedRoots: s.positive, Hits: len(s.objects),
			MultipleEnds: s.ambiguous, Limited: s.limited, Unavailable: s.unavailable, CheckedBytes: remaining - s.remaining,
			Basis: basis, Examples: s.examples,
		})
		keys, remaining = s.keys, s.remaining
		candidates -= len(s.objects)
	}
	return result, ctx.Err()
}
