package binary

import (
	"bytes"
	"context"
	"errors"
	"io"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
)

// ZIPPrefixBudget bounds the additional work of considering several
// end markers in the same logical file or in alternate mappings. A
// caller owns one instance per search. Consumption is not refunded.
type ZIPPrefixBudget struct {
	Markers       int
	DirectoryWork int64
	Expanded      int64
}

type prefixZIPCheck struct {
	limits  *ZIPPrefixBudget
	limited bool
}

type ZIPPrefixResult struct {
	Matches                []validate.Match
	Gap, Limited, Rejected bool
}

// ZIPPrefixes verifies nonempty archives starting at zero, not nested
// hits. Walk every byte including comments that a directory parser can
// legally skip. A readable ending preceding a gap can still be checked.
func ZIPPrefixes(ctx context.Context, v content.View, size, expanded int64, limits *ZIPPrefixBudget) (ZIPPrefixResult, error) {
	var report ZIPPrefixResult
	if limits == nil || limits.Markers < 0 || limits.DirectoryWork < 0 || limits.Expanded < 0 || expanded < 1 || size < 1 || v == nil || v.Descriptor().Read.Offset != 0 {
		return report, c.ErrRange
	}
	if e := ctx.Err(); e != nil {
		return report, e
	}
	stream, e := content.NewStream(ctx, v, c.Span{Length: size})
	if e != nil {
		return report, e
	}
	offsets, gap, e := zipPrefixMarkers(ctx, stream, limits)
	if e != nil {
		return report, e
	}
	report.Gap = gap
	seen := stream.Position()
	q := c.Request{MaxRecord: seen, MaxExpanded: expanded}
	check := prefixZIPCheck{limits: limits}
	for _, off := range offsets {
		if seen-off < 22 {
			break
		}
		matches, e := zipEnd(ctx, v, off, q, &check)
		if e != nil {
			return ZIPPrefixResult{}, e
		}
		for _, m := range matches {
			if m.Back != off || m.Back == 0 {
				continue
			}
			switch m.Result {
			case "passed":
				if m.End > seen || m.End < off+22 || m.Anchor != off {
					return ZIPPrefixResult{}, c.ErrCorrupt
				}
				report.Matches = append(report.Matches, m)
			case "failed", "structured":
				report.Rejected = true
			}
		}
	}
	report.Limited = check.limited
	return report, nil
}

func zipPrefixMarkers(ctx context.Context, stream *content.Stream, limits *ZIPPrefixBudget) ([]int64, bool, error) {
	var positions []int64
	var buf [32<<10 + 3]byte
	keep := 0
	for {
		if e := ctx.Err(); e != nil {
			return nil, false, e
		}
		base := stream.Position() - int64(keep)
		n, e := stream.Read(buf[keep:])
		if errors.Is(e, content.ErrGap) {
			return positions, true, nil
		}
		if e == io.EOF {
			return positions, false, nil
		}
		if e != nil {
			return nil, false, e
		}
		if n == 0 {
			return nil, false, io.ErrNoProgress
		}
		data := buf[:keep+n]
		for i := 0; i < len(data); {
			j := bytes.Index(data[i:], []byte(ZIPEnd))
			if j < 0 {
				break
			}
			if limits.Markers == 0 || len(positions) >= 1<<16 {
				return nil, false, c.ErrBudget
			}
			limits.Markers--
			positions = append(positions, base+int64(i+j))
			i += j + len(ZIPEnd)
		}
		keep = min(len(data), len(ZIPEnd)-1)
		copy(buf[:keep], data[len(data)-keep:])
	}
}
