// Package flash maps authorized offline NAND captures. Geometry,
// correction status and bad-block marks must come from the acquisition
// format. The library never probes hardware or performs ECC correction.
package flash

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"slices"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

const Algorithm = "nand/1"

type Geometry = c.FlashGeometry
type Mark = c.FlashMark

const (
	Main          = "main"
	Spare         = "spare"
	Block         = "block"
	Unchecked     = "unchecked"
	Verified      = "verified"
	Corrected     = "corrected"
	Uncorrectable = "uncorrectable"
	Bad           = "bad"
)

type spot struct {
	area  string
	index int64
}

// Pages presents a logical main-area view. Its input member coordinates
// refer to the stored capture, including any interleaved spare area.
type Pages struct {
	d             f.Descriptor
	data, tags    f.View
	geometry      Geometry
	count, stride int64
	marks         map[spot]Mark
}

// NewPages accepts either a main-only capture (SpareSize=0), a packed
// [main,spare] capture, or two members with separate main and spare pages.
// It checks dimensions and copies acquisition notes without reading bytes.
func NewPages(id string, g Geometry, data, spare f.View, notes []Mark) (*Pages, error) {
	if data == nil || id == "" || !f.ValidText(id, 256) || g.PageSize < 1 || g.PageSize > 1<<20 || g.SpareSize < 0 || g.SpareSize > 1<<20 || g.PagesPerBlock < 1 || g.PagesPerBlock > 1<<20 {
		return nil, f.ErrRange
	}
	if len(notes) > 1<<16 {
		return nil, f.ErrBudget
	}
	valid := func(s f.Descriptor) bool {
		return s.ID != "" && s.ID != id && f.ValidText(s.ID, 256) && s.Version != "" && f.ValidText(s.Version, 512) && s.Read.Valid() && s.Read.Offset == 0
	}
	src := data.Descriptor()
	if !valid(src) {
		return nil, f.ErrRange
	}
	parents := []string{src.ID}
	versions := []string{src.Version}
	stride := g.PageSize
	if spare == nil {
		stride += g.SpareSize
	}
	count := src.Read.Length / stride
	if count == 0 || src.Read.Length%stride != 0 || count%g.PagesPerBlock != 0 {
		return nil, f.ErrRange
	}
	if spare != nil {
		aux := spare.Descriptor()
		if !valid(aux) || aux.ID == src.ID || g.SpareSize == 0 || count > math.MaxInt64/g.SpareSize || aux.Read.Length != count*g.SpareSize {
			return nil, f.ErrRange
		}
		parents = append(parents, aux.ID)
		versions = append(versions, aux.Version)
	}
	p := &Pages{geometry: g, data: data, tags: spare, stride: stride, count: count, marks: make(map[spot]Mark, len(notes))}
	for _, m := range notes {
		if m.Index < 0 || m.Source == "" || !f.ValidText(m.Source, 256) {
			return nil, f.ErrRange
		}
		switch m.Area {
		case Block:
			if m.Index >= count/g.PagesPerBlock || m.Condition != Bad {
				return nil, f.ErrRange
			}
		case Main, Spare:
			if m.Index >= count || m.Area == Spare && g.SpareSize == 0 || m.Condition != Verified && m.Condition != Corrected && m.Condition != Uncorrectable {
				return nil, f.ErrRange
			}
		default:
			return nil, f.ErrRange
		}
		k := spot{m.Area, m.Index}
		if _, ok := p.marks[k]; ok {
			return nil, f.ErrCorrupt
		}
		p.marks[k] = m
	}
	notes = slices.Clone(notes)
	slices.SortFunc(notes, func(a, b Mark) int { return cmp.Or(cmp.Compare(a.Area, b.Area), cmp.Compare(a.Index, b.Index)) })
	desc := f.Descriptor{ID: id, Kind: "nand", Parents: parents, Read: f.Span{Length: count * g.PageSize}}
	if len(notes) == 0 {
		notes = nil
	}
	b, e := json.Marshal(struct {
		Geometry Geometry
		Desc     f.Descriptor
		Versions []string
		Marks    []Mark
	}{g, desc, versions, notes})
	if e != nil {
		return nil, e
	}
	sum := sha256.Sum256(b)
	desc.Version = Algorithm + "/" + hex.EncodeToString(sum[:])
	p.d = desc
	return p, nil
}

func (p *Pages) Descriptor() f.Descriptor { d := p.d; d.Parents = slices.Clone(d.Parents); return d }
func (p *Pages) Count() int64             { return p.count }
func (p *Pages) Geometry() Geometry       { return p.geometry }

// Area contains a stored location and its independent acquisition mark.
// A physical gap never changes the caller-provided mark to another claim.
type Area struct {
	Member string
	Span   f.Span
	Mark   Mark
}
type Location struct {
	Index, Block, InBlock int64
	Main, Spare           Area
	BlockMark             Mark
}

func (p *Pages) Locate(page int64) (Location, error) {
	if p == nil || page < 0 || page >= p.count {
		return Location{}, f.ErrRange
	}
	g := p.geometry
	loc := Location{Index: page, Block: page / g.PagesPerBlock, InBlock: page % g.PagesPerBlock}
	loc.BlockMark = p.marks[spot{Block, loc.Block}]
	mark := func(area string) Mark {
		if m, ok := p.marks[spot{area, page}]; ok {
			return m
		}
		return Mark{Area: area, Index: page, Condition: Unchecked}
	}
	loc.Main = Area{Member: p.d.Parents[0], Span: f.Span{Offset: page * p.stride, Length: g.PageSize}, Mark: mark(Main)}
	if g.SpareSize > 0 {
		loc.Spare = Area{Member: loc.Main.Member, Span: f.Span{Offset: loc.Main.Span.End(), Length: g.SpareSize}, Mark: mark(Spare)}
		if p.tags != nil {
			loc.Spare.Member = p.d.Parents[1]
			loc.Spare.Span.Offset = page * g.SpareSize
		}
	}
	return loc, nil
}

// Page keeps missing areas nil. Bad blocks suppress main-area bytes but
// preserve separately readable spare labels for forensic identification.
// A caller must still reject tags from a bad block for normal mapping.
type Page struct {
	Location
	Data, Tags []byte
}

func (p *Pages) ReadPage(ctx context.Context, index int64) (Page, error) {
	loc, e := p.Locate(index)
	if e != nil || ctx == nil {
		return Page{}, f.ErrRange
	}
	if e = ctx.Err(); e != nil {
		return Page{}, e
	}
	r := Page{Location: loc}
	var ok bool
	if loc.BlockMark.Condition != Bad && loc.Main.Mark.Condition != Uncorrectable {
		r.Data, ok, e = f.Exact(ctx, p.data, loc.Main.Span.Offset, loc.Main.Span.Length)
		if !ok {
			r.Data = nil
		}
		if e != nil {
			return Page{}, e
		}
	}
	if loc.Spare.Span.Length > 0 && loc.Spare.Mark.Condition != Uncorrectable {
		tags := p.tags
		if tags == nil {
			tags = p.data
		}
		r.Tags, ok, e = f.Exact(ctx, tags, loc.Spare.Span.Offset, loc.Spare.Span.Length)
		if !ok {
			r.Tags = nil
		}
		if e != nil {
			return Page{}, e
		}
	}
	return r, ctx.Err()
}

// Read preserves all page positions, including bad blocks. It never
// silently skips a page, consumes a tag as data, or guesses missing bytes.
func (p *Pages) Read(ctx context.Context, w f.Span, emit func(f.Piece) error) error {
	if p == nil {
		return f.ErrRange
	}
	return p.read(ctx, p.d, false, w, emit)
}

type tagView struct {
	d     f.Descriptor
	pages *Pages
}

func (v *tagView) Descriptor() f.Descriptor { d := v.d; d.Parents = slices.Clone(d.Parents); return d }
func (v *tagView) Read(ctx context.Context, w f.Span, emit func(f.Piece) error) error {
	return v.pages.read(ctx, v.d, true, w, emit)
}

// SpareView separates tag bytes from data. Bad blocks remain unavailable
// in both public streams. Use ReadPage to inspect their physical labels.
func (p *Pages) SpareView() (f.View, error) {
	if p == nil {
		return nil, f.ErrRange
	}
	return p.SpareAs(p.d.ID + "/spare")
}

// SpareAs returns the tag view under a storage graph layer ID.
func (p *Pages) SpareAs(id string) (f.View, error) {
	if p == nil || p.geometry.SpareSize == 0 || id == "" || !f.ValidText(id, 256) || id == p.d.ID {
		return nil, f.ErrRange
	}
	d := p.Descriptor()
	d.Kind = "nand-spare"
	d.Version += "/spare"
	d.ID = id
	d.Read.Length = p.count * p.geometry.SpareSize
	if slices.Contains(d.Parents, d.ID) {
		return nil, f.ErrRange
	}
	return &tagView{d, p}, nil
}

func (p *Pages) read(ctx context.Context, d f.Descriptor, tags bool, w f.Span, emit func(f.Piece) error) error {
	if ctx == nil || emit == nil || !d.Read.Contains(w) {
		return f.ErrRange
	}
	size, src, kind := p.geometry.PageSize, p.data, "nand-page"
	if tags {
		size, kind = p.geometry.SpareSize, "nand-spare"
		if p.tags != nil {
			src = p.tags
		}
	}
	for at := w.Offset; at < w.End(); {
		if e := ctx.Err(); e != nil {
			return e
		}
		loc, e := p.Locate(at / size)
		if e != nil {
			return e
		}
		delta := at % size
		n := min(w.End()-at, size-delta)
		area := loc.Main
		if tags {
			area = loc.Spare
		}
		mark := area.Mark
		if loc.BlockMark.Condition == Bad {
			mark = loc.BlockMark
		}
		m := f.Mapping{View: d.ID, Kind: kind, Logical: at, Parent: area.Member, Address: area.Span.Offset + delta, Table: area.Member, Record: area.Span.Offset, Condition: mark.Condition, Observation: mark.Source}
		if mark.Condition == Bad || mark.Condition == Uncorrectable {
			e = content.MappedVirtual(ctx, m, n, c.Missing, "acquisition marked "+mark.Condition, emit)
		} else {
			e = content.MappedRead(ctx, src, m, n, emit)
		}
		if e != nil {
			return e
		}
		at += n
	}
	return ctx.Err()
}
