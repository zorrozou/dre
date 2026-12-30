package ext4

import (
	"context"
	"fmt"

	"github.com/zorrozou/dre/internal/content"
	gz "github.com/zorrozou/dre/internal/validate/gzip"
	"github.com/zorrozou/dre/pkg/filecheck"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

var _ f.PriorExpansion = rawDriver{}

func (r rawDriver) UsesPriorExpansion() bool { return r.gzip }

// Both the root scan and the independent leaf walk require a header
// at logical zero. A header in slack or inside another file cannot
// establish the identity of an unrelated extent tree.
func (s *rawSearch) starts(b []byte) bool {
	if len(b) != 4 {
		return false
	}
	if s.gzip {
		return b[0] == 0x1f && b[1] == 0x8b && b[2] == 8 && b[3]&0xe0 == 0
	}
	return string(b) == "\x3f\xd7\x6c\x17"
}

func (s *rawSearch) prefixEvidence(hit filecheck.Record) f.Finding {
	if s.gzip {
		return f.Finding{Check: "GZIP member", Result: "passed", Reason: fmt.Sprintf("one compressed member at logical zero, CRC32 and uncompressed length checked, %d original bytes; no claim about a following member", hit.Region.Length)}
	}
	return f.Finding{Check: "Lucene envelope", Result: "passed", Reason: fmt.Sprintf("CRC32 through the footer header, checked prefix %d bytes, codec hex %s, version %d, extension hint %s", hit.Region.Length, hit.Header.NameHex, hit.Header.Version, hit.Header.ExtensionHint)}
}

// Validate only the first member. A complete gzip trailer determines
// its exact boundary. Never infer the size of a containing file from it.
// Even a structurally described hole is excluded from a compressed prefix:
// a missing or unwritten trailer cannot be supplied as zeros.
func (s *rawSearch) gzipPrefix(ctx context.Context, m rawMapping, view content.View, runs []f.Run) (bool, error) {
	if len(m.assumed) != 0 {
		return false, f.ErrCorrupt
	}
	end := int64(0)
	for _, r := range runs {
		if r.State != f.Data {
			break
		}
		end = r.End()
	}
	if end < 10 {
		return false, nil
	}
	matches, e := gz.CheckWithBudget(ctx, view, 0, end, s.options.MaxExpanded, &s.expandLeft)
	if e != nil {
		return false, e
	}
	if len(matches) == 0 {
		return false, nil
	}
	if len(matches) != 1 {
		return false, f.ErrCorrupt
	}
	hit := matches[0]
	switch hit.Result {
	case "unbounded":
		if hit.Reason == gz.GapBeforeEnd || end < runs[len(runs)-1].End() {
			s.unavailable++
		} else if hit.Reason == gz.ExpansionLimit || end == s.options.MaxRecord {
			s.limited++
		} else if e = s.rememberShort(runs); e != nil {
			return false, e
		}
		return false, nil
	case "failed":
		s.badGzip++
		return false, nil
	case "passed":
	default:
		return false, f.ErrCorrupt
	}
	if hit.Codec != "gzip" || hit.End < 20 || hit.End > end {
		return false, f.ErrCorrupt
	}
	// The output is the mapped compressed bytes only. Never use Name or
	// Comment from the gzip header as a filename or delivery authority.
	consumed, e := m.runs(s.layout.block, s.member.ID, hit.End)
	if e != nil {
		return false, e
	}
	for _, r := range consumed {
		if r.State != f.Data {
			return false, f.ErrCorrupt
		}
	}
	rec := filecheck.Record{Region: f.Span{Length: hit.End}, Readable: hit.End, Codec: hit.Codec, Result: hit.Result, Grade: "verified"}
	if e = s.accept(m, consumed, rec, false); e != nil {
		return false, e
	}
	return true, nil
}
