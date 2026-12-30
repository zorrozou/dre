package ext4

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/zorrozou/dre/internal/content"
	"github.com/zorrozou/dre/pkg/filecheck"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type rawDriver struct {
	leaves  bool
	format  priorFormat
	options f.PriorOptions
}

var _ f.PriorChains = rawDriver{}

func (r rawDriver) SupportsChains() bool { return r.leaves }

func (rawDriver) Spec() f.Spec { return Driver{}.Spec() }
func (r rawDriver) WithPriorLayout(opts f.PriorOptions) (f.Driver, error) {
	b := opts.BlockSize
	if b < 1024 || b > 65536 || b&(b-1) != 0 || opts.MaxRecord < 25 || opts.MaxCandidates < 1 || opts.MaxCandidates > 100000 {
		return nil, f.ErrRange
	}
	if r.UsesPriorExpansion() && (opts.MaxExpanded < 1 || opts.Chain.MaxGaps != 0 || opts.Chain.MaxGapBytes != 0) {
		return nil, f.ErrRange
	}
	r.options = opts
	return r, nil
}

func (rawDriver) ValidateMembers(s []f.Slot) error {
	if len(s) != 1 || s[0].Missing || s[0].Role != "data" {
		return f.ErrRange
	}
	return nil
}

func (r rawDriver) Probe(ctx context.Context, v f.Volume) (f.Probe, error) {
	if e := ctx.Err(); e != nil {
		return f.Probe{}, e
	}
	m, e := v.Single()
	if e != nil {
		return f.Probe{}, e
	}
	if _, e = r.WithPriorLayout(r.options); e != nil {
		return f.Probe{}, e
	}
	if m.Size < 2*r.options.BlockSize {
		return f.Probe{Reason: "input too small for prior extent pages"}, nil
	}
	return f.Probe{Matched: true, BlockSize: r.options.BlockSize, VolumeID: fmt.Sprintf("prior-ext4-%d", r.options.BlockSize),
		Reason: "explicit prior geometry, not an authenticated current volume identity"}, nil
}

// A search is private to one Open. Reopening must reproduce the same
// ordered candidates without relying on a live filesystem or cached pages.
type rawSearch struct {
	format priorFormat

	badArchive                                          int
	shortArchive                                        physicalPrefixes
	archiveBudget                                       archiveAllowance
	survey                                              bool
	formats                                             []f.BlockFormatEvidence
	selected                                            int
	positive                                            int
	examples                                            []f.BlockExample
	anchors                                             map[int64]map[int]bool
	saved                                               int
	options                                             f.PriorOptions
	layout                                              *rawLayout
	volume                                              f.Volume
	member                                              f.Member
	probe                                               f.Probe
	byMapping                                           map[[32]byte]int
	objects                                             []f.Object
	issues                                              []f.Finding
	keys                                                int
	remaining                                           int64
	invalid, unavailable, ambiguous, duplicate, limited int
}

func (r rawDriver) Open(ctx context.Context, v f.Volume, p f.Probe) (f.Scanner, error) {
	current, e := r.Probe(ctx, v)
	if e != nil {
		return nil, e
	}
	if !p.Matched || current != p {
		return nil, f.ErrCorrupt
	}
	m, e := v.Single()
	if e != nil {
		return nil, e
	}
	layouts, e := collectLayouts(ctx, m, []int64{p.BlockSize})
	if e != nil {
		return nil, e
	}
	search := newRawSearch(v, m, p, r.options, layouts[0])
	search.format = r.format
	search.archiveBudget = newArchiveAllowance()

	if e = search.scanTrees(ctx, r.leaves); e != nil {
		return nil, e
	}
	if r.leaves {
		if e = search.scanLeaves(ctx); e != nil {
			return nil, e
		}
	}
	search.diagnostics()
	return search, nil
}

func newRawSearch(v f.Volume, m f.Member, p f.Probe, opts f.PriorOptions, l *rawLayout) *rawSearch {
	return &rawSearch{options: opts, layout: l, volume: v, member: m, probe: p, byMapping: map[[32]byte]int{}, keys: 8 << 20, remaining: 4 << 30}
}

func (s *rawSearch) scanTrees(ctx context.Context, separateLeaves bool) error {
	for _, id := range s.layout.roots {
		if e := ctx.Err(); e != nil {
			return e
		}
		if separateLeaves && s.layout.nodes[id].level == 0 {
			continue
		}
		m, e := s.layout.tree(ctx, id, &s.keys)
		if errors.Is(e, f.ErrCorrupt) {
			s.invalid++
			continue
		}
		if e != nil {
			return e
		}
		before := len(s.objects)
		found, e := s.evaluate(ctx, m)
		if e != nil {
			return e
		}
		if s.survey && found {
			s.positive++
			name := ""
			if len(s.formats) != 0 {
				if s.selected < 0 || s.selected >= len(s.formats) {
					return f.ErrCorrupt
				}
				row := &s.formats[s.selected]
				name = row.Format
				row.CheckedRoots++
				row.Hits += len(s.objects) - before
			}
			if len(s.examples) < 8 {
				s.examples = append(s.examples, f.BlockExample{Format: name, Offset: id * s.layout.block, PageSHA256: fmt.Sprintf("%x", s.layout.nodes[id].fingerprint)})
			}
		}
	}
	return nil
}

func (s *rawSearch) diagnostics() {
	add := func(code, why string, n int64) {
		if n > 0 {
			s.issues = append(s.issues, f.Finding{Check: "prior extent tree", Result: code, Reason: fmt.Sprintf("%d %s", n, why)})
		}
	}
	add("missing", "unavailable metadata page locations in authorized range", s.layout.missing)
	add("rejected", "candidate roots failed tree checks", int64(s.invalid))
	add("unknown", "possible envelopes reach an unreadable range", int64(s.unavailable))
	if s.format == priorGZIP || s.format == priorZIP {
		plural, detail, name := "gzip members", "invalid gzip members or checksum failures", "gzip"
		if s.format == priorZIP {
			plural, detail, name = "ZIP archives", "invalid or unverified ZIP archives", "ZIP"
		}
		add("limited", "possible "+plural+" reached a compressed or expanded byte limit", int64(s.limited))
		add("rejected", detail, int64(s.badArchive))
		for _, o := range s.objects {
			s.shortArchive.cover(o.Runs)
		}
		add("truncated", "distinct "+name+" mapping prefixes without a verified continuation", int64(len(s.shortArchive)))
		s.shortArchive = nil
	} else {
		add("limited", "mappings with a possible envelope beyond the requested record limit", int64(s.limited))
	}
	add("ambiguous", "mappings with multiple matching endings, independent digest required", int64(s.ambiguous))
}

func (s *rawSearch) Next(ctx context.Context, cursor uint64, limit int) (f.Batch, error) {
	if err := ctx.Err(); err != nil {
		return f.Batch{}, err
	}
	if cursor > uint64(len(s.objects)) || limit < 1 || limit > 128 {
		return f.Batch{}, f.ErrRange
	}
	end := min(int(cursor)+limit, len(s.objects))
	result := f.Batch{Objects: s.objects[cursor:end], Next: uint64(end), Done: end == len(s.objects)}
	if cursor == 0 {
		result.Issues = s.issues
	}
	return result, nil
}

// Only the selected format at logical offset zero can establish a candidate
// prefix. Internal matches cannot promote an unrelated orphan tree. A second
// valid ending remains a separate ambiguity, never a longest-prefix guess.
func (s *rawSearch) evaluate(ctx context.Context, m rawMapping) (bool, error) {
	runs, e := m.runs(s.layout.block, s.member.ID, s.options.MaxRecord)
	if e != nil {
		return false, e
	}
	size := runs[len(runs)-1].End()
	if size < 25 || runs[0].State != f.Data {
		return false, nil
	}
	proposal := f.Object{Status: f.Historical, Size: size, Runs: runs}
	v, e := s.volume.MapObject("prior-prefix", proposal)
	if e != nil {
		return false, e
	}
	first, ok, e := f.Exact(ctx, v, 0, 4)
	if e != nil {
		return false, e
	}
	if !ok {
		s.unavailable++
		return false, nil
	}
	if len(s.formats) > 0 {
		if !s.survey {
			return false, f.ErrCorrupt
		}
		s.selected = -1
		for i, v := range s.formats {
			var known bool
			s.format, known = surveyFormat(v.Format)
			if !known {
				return false, f.ErrCorrupt
			}
			if s.starts(first) {
				s.selected = i
				break
			}
		}
		if s.selected < 0 {
			return false, nil
		}
	} else if !s.starts(first) {
		return false, nil
	}
	if size > s.remaining {
		return false, f.ErrBudget
	}
	s.remaining -= size
	switch s.format {
	case priorGZIP, priorZIP:
		return s.archivePrefix(ctx, m, v, runs)
	case priorLucene:
	default:
		return false, f.ErrCorrupt
	}
	if len(m.assumed) > 0 {
		if s.options.Chain.MaxGaps == 0 {
			return false, f.ErrCorrupt
		}
		v = content.ZeroHypothesis{View: v}
	}
	report, e := filecheck.Scan(ctx, v, filecheck.Options{Formats: []string{"lucene"}, MaxBytes: s.options.MaxRecord, MaxRecords: 100000})
	if e != nil {
		return false, e
	}
	last := m.extents[len(m.extents)-1]
	clipped := (last.logical+last.count)*s.layout.block > size
	if clipped {
		s.limited++
	}
	if len(report.Gaps) > 0 {
		s.unavailable++
	}
	incomplete := clipped || len(report.Gaps) > 0
	found, ambiguous := false, false
	for _, hit := range report.Records {
		if hit.Region.Offset != 0 || hit.Result != "passed" || hit.Readable != hit.Region.Length || (hit.Grade != "verified" && hit.Grade != "ambiguous") {
			continue
		}
		// A zero hypothesis must never manufacture a footer, including
		// the trailing checksum bytes. The header precedes the first gap.
		if slices.ContainsFunc(m.assumed, func(g f.Span) bool { return g.Offset < hit.Region.Length && g.End() > hit.Region.Length-16 }) {
			continue
		}
		consumed, e := m.runs(s.layout.block, s.member.ID, hit.Region.Length)
		if e != nil {
			return false, e
		}
		if e = s.accept(m, consumed, hit, incomplete); e != nil {
			return false, e
		}
		ambiguous = ambiguous || hit.Grade == "ambiguous"
		found = true
	}
	if ambiguous {
		s.ambiguous++
	}
	return found, nil
}

// Identity is derived from the consumed mapping rather than content alone.
// A second physical copy of the same payload is an independent result.
func (s *rawSearch) accept(m rawMapping, runs []f.Run, hit filecheck.Record, incomplete bool) error {
	// Bound total construction work even when the same prefix has many
	// plausible endings and many duplicate root pages.
	if len(runs) > s.keys {
		return f.ErrBudget
	}
	s.keys -= len(runs)
	encoded, e := json.Marshal(runs)
	if e != nil {
		return e
	}
	key := sha256.Sum256(encoded)
	i, exists := s.byMapping[key]
	if !exists {
		s.saved += len(encoded) + 512
		if len(s.objects) >= s.options.MaxCandidates || s.saved > 16<<20 {
			return f.ErrBudget
		}
		obj := f.Object{Key: f.Key{Volume: s.probe.VolumeID, Object: fmt.Sprintf("extent-%x", key)}, Status: f.Historical, Size: hit.Region.Length, Runs: runs}
		obj.Evidence = []f.Finding{
			{Check: "prior extent mapping", Result: "structural", Reason: fmt.Sprintf("prior block size %d, logical offset 0, mapping SHA-256 %x", s.layout.block, key)},

			s.prefixEvidence(hit),
			{Check: "identity", Result: "unknown", Reason: "no authenticated inode, generation, original length, path, allocation history or inode-seeded metadata checksum"},
		}
		for _, r := range runs {
			if r.State == f.AssumedZero {
				obj.Evidence[1].Result = "conditional"
				obj.Evidence[1].Reason += " under an explicit zero hypothesis only"
				break
			}
		}
		i = len(s.objects)
		s.byMapping[key] = i
		s.objects = append(s.objects, obj)
	} else {
		if !slices.Equal(s.objects[i].Runs, runs) {
			return f.ErrCorrupt
		}
		s.duplicate++
	}
	obj := &s.objects[i]
	if hit.Grade == "ambiguous" && !obj.RequireDigest {
		obj.RequireDigest = true
		obj.Evidence = append(obj.Evidence, f.Finding{Check: "prior extent boundary", Result: "ambiguous", Reason: "several matching prefix lengths, independent original digest required for delivery"})
	}
	if incomplete && !obj.RequireDigest {
		obj.RequireDigest = true
		obj.Evidence = append(obj.Evidence, f.Finding{Check: "prior extent boundary", Result: "incomplete", Reason: "a gap or record limit may hide another ending, independent original digest required for delivery"})
	}
	if m.chain {
		// The shorter prefix has already been considered on this path.
		// Update its boundary restrictions but do not attribute unused pages.
		if m.previousEnd >= hit.Region.Length {
			if !exists {
				return f.ErrCorrupt
			}
			return nil
		}
		at := m.pages[0].id
		if s.anchors[at] == nil {
			s.anchors[at] = map[int]bool{}
		}
		s.anchors[at][i] = true
	}
	// Group page locations and independent fingerprints to stay within the
	// public finding size. Include alternate roots even for a common prefix.
	for j := 0; j < len(m.pages); j += 16 {
		if len(obj.Evidence) >= 256 {
			return f.ErrBudget
		}
		var text strings.Builder
		source := "root"
		if m.chain {
			source = "independent leaf sequence from"
		}
		fmt.Fprintf(&text, "%s %d, member-relative byte offset / level / SHA-256", source, m.pages[0].id)
		for _, p := range m.pages[j:min(len(m.pages), j+16)] {
			fmt.Fprintf(&text, " %d/%d/%x", p.id*s.layout.block, p.level, p.fingerprint)
		}
		s.saved += text.Len()
		if s.saved > 16<<20 {
			return f.ErrBudget
		}
		obj.Evidence = append(obj.Evidence, f.Finding{Check: "prior extent pages", Result: "observed", Reason: text.String()})
	}
	return nil
}
