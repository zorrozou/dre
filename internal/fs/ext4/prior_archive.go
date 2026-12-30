package ext4

import (
	"context"
	"fmt"

	"github.com/zorrozou/dre/internal/content"
	"github.com/zorrozou/dre/internal/validate"
	bin "github.com/zorrozou/dre/internal/validate/binary"
	"github.com/zorrozou/dre/pkg/filecheck"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type priorFormat uint8

const (
	priorLucene priorFormat = iota
	priorGZIP
	priorZIP
)

var _ f.PriorExpansion = rawDriver{}

func (r rawDriver) UsesPriorExpansion() bool { return r.format == priorGZIP || r.format == priorZIP }

// Both the root scan and the independent leaf walk require a header
// at logical zero. A header in slack or inside another file cannot
// establish the identity of an unrelated extent tree.
func (s *rawSearch) starts(b []byte) bool {
	if len(b) != 4 {
		return false
	}
	if s.format == priorZIP {
		return string(b) == bin.ZIPLocal
	}
	if s.format == priorGZIP {
		return b[0] == 0x1f && b[1] == 0x8b && b[2] == 8 && b[3]&0xe0 == 0
	}
	return string(b) == "\x3f\xd7\x6c\x17"
}

func (s *rawSearch) prefixEvidence(hit filecheck.Record) f.Finding {
	if s.format == priorZIP {
		return f.Finding{Check: "ZIP archive", Result: "passed", Reason: fmt.Sprintf("single-volume %s from logical zero, directory, local records, member CRC32 and expanded lengths checked through %d original bytes; metadata and names not authenticated", hit.Codec, hit.Region.Length)}
	}
	if s.format == priorGZIP {
		return f.Finding{Check: "GZIP member", Result: "passed", Reason: fmt.Sprintf("one compressed member at logical zero, CRC32 and uncompressed length checked, %d original bytes; no claim about a following member", hit.Region.Length)}
	}
	return f.Finding{Check: "Lucene envelope", Result: "passed", Reason: fmt.Sprintf("CRC32 through the footer header, checked prefix %d bytes, codec hex %s, version %d, extension hint %s", hit.Region.Length, hit.Header.NameHex, hit.Header.Version, hit.Header.ExtensionHint)}
}

// Compressed data cannot be reconstructed using a guessed zero or an
// unwritten extent, even if the missing fields would legitimately be zero.
func (s *rawSearch) archivePrefix(ctx context.Context, m rawMapping, view content.View, runs []f.Run) (bool, error) {
	if len(m.assumed) != 0 {
		return false, f.ErrCorrupt
	}
	var end int64
	for _, r := range runs {
		if r.State != f.Data {
			break
		}
		end = r.End()
	}
	if s.format == priorGZIP {
		return s.gzipPrefix(ctx, m, view, runs, end)
	}
	return s.zipPrefix(ctx, m, view, runs, end)
}

func (s *rawSearch) acceptArchive(m rawMapping, hit validate.Match, ambiguous, incomplete bool) error {
	consumed, e := m.runs(s.layout.block, s.member.ID, hit.End)
	if e != nil {
		return e
	}
	if len(consumed) == 0 || consumed[len(consumed)-1].End() != hit.End {
		return f.ErrCorrupt
	}
	for _, r := range consumed {
		if r.State != f.Data {
			return f.ErrCorrupt
		}
	}
	rec := filecheck.Record{Region: f.Span{Length: hit.End}, Readable: hit.End, Codec: hit.Codec, Result: hit.Result, Grade: "verified"}
	if ambiguous {
		rec.Grade = "ambiguous"
	}
	return s.accept(m, consumed, rec, incomplete)
}

type archiveAllowance = bin.ZIPPrefixBudget

func newArchiveAllowance() archiveAllowance {
	return archiveAllowance{Markers: 65536, DirectoryWork: 4 << 30, Expanded: 4 << 30}
}

func (s *rawSearch) zipPrefix(ctx context.Context, m rawMapping, view content.View, runs []f.Run, end int64) (bool, error) {
	// A mixed survey has one cumulative expansion budget, including
	// unsuccessful attempts, across sizes and both archive formats.

	r, e := bin.ZIPPrefixes(ctx, view, end, s.options.MaxExpanded, &s.archiveBudget)

	if e != nil {
		return false, e
	}
	// Unlike the first gzip member, an earlier ZIP directory can be
	// part of a longer valid stored member. A missing range or ceiling
	// cannot turn an observed prefix into a unique boundary.
	last := m.extents[len(m.extents)-1]
	limited := r.Limited || (last.logical+last.count)*s.layout.block > runs[len(runs)-1].End()
	missing := r.Gap || end < runs[len(runs)-1].End()
	if limited {
		s.limited++
	}
	if missing {
		s.unavailable++
	}
	if r.Rejected {
		s.badArchive++
	}
	if len(r.Matches) == 0 {
		if !limited && !missing && !r.Rejected {
			if e = s.rememberShort(runs); e != nil {
				return false, e
			}
		}
		return false, nil
	}
	multiple := len(r.Matches) > 1
	if multiple {
		s.ambiguous++
	}
	for _, hit := range r.Matches {
		if hit.Codec != "zip" && hit.Codec != "zip64" || hit.End > end || hit.Result != "passed" {
			return false, f.ErrCorrupt
		}
		if e = s.acceptArchive(m, hit, multiple, limited || missing); e != nil {
			return false, e
		}
	}
	return true, nil
}
