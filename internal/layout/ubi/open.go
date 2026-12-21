package ubi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"slices"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/pkg/flash"
)

type scan struct {
	ctx     context.Context
	src     content.View
	opt     c.UBIOptions
	proof   c.UBIAssembly
	h       hash.Hash
	disk    ec
	headers []header
	tables  [2]*header
}

func (s *scan) read(off, n int64) ([]byte, bool, error) {
	b, ok, e := content.Exact(s.ctx, s.src, off, n)
	if e != nil {
		return nil, false, e
	}
	var a [17]byte
	be.PutUint64(a[:8], uint64(off))
	be.PutUint64(a[8:], uint64(n))
	if ok {
		a[16] = 1
	}
	s.h.Write(a[:])
	if ok {
		s.h.Write(b)
	}
	return b, ok, nil
}

// Suppressing a whole PEB requires an explicit bad-block mark on every
// byte. An ordinary gap may conceal the newest mapping for any volume.
func (s *scan) bad(off int64) (bool, error) {
	next := off
	ok := true
	w := c.Span{Offset: off, Length: s.opt.EraseSize}
	e := s.src.Read(s.ctx, w, func(p content.Piece) error {
		if p.Offset != next || !w.Contains(p.Span) {
			return c.ErrCorrupt
		}
		next = p.Span.End()
		if p.State != c.Missing || p.Mapping == nil || p.Mapping.Kind != "nand-page" || p.Mapping.Condition != "bad" || p.Mapping.Observation == "" {
			ok = false
		}
		return nil
	})
	return ok && next == w.End(), e
}
func (s *scan) erased(off, n int64) error {
	b, ok, e := s.read(off, n)
	if e != nil {
		return e
	}
	if !ok || !filled(b, 0xff) {
		return c.ErrCorrupt
	}
	s.proof.FreeBlocks++
	return nil
}
func (s *scan) collect() error {
	size := s.opt.EraseSize
	count := s.src.Descriptor().Read.Length / size
	for i := int64(0); i < count; i++ {
		if e := s.ctx.Err(); e != nil {
			return e
		}
		off := i * size
		b, ok, e := s.read(off, 64)
		if e != nil {
			return e
		}
		if !ok {
			skip, e := s.bad(off)
			if e != nil {
				return e
			}
			if !skip {
				return fmt.Errorf("%w: unknown eraseblock owner at %d", c.ErrCorrupt, i)
			}
			s.proof.BadBlocks++
			continue
		}
		if filled(b, 0xff) {
			if e = s.erased(off+64, size-64); e != nil {
				return e
			}
			continue
		}
		h, e := decodeEC(b, s.opt)
		if e != nil {
			return fmt.Errorf("%w: erase header %d", e, i)
		}
		if s.disk.data == 0 {
			s.disk = h
		} else if s.disk != h {
			return fmt.Errorf("%w: mixed UBI geometry or image generation", c.ErrCorrupt)
		}
		b, ok, e = s.read(off+h.vid, 64)
		if e != nil {
			return e
		}
		if !ok {
			return fmt.Errorf("%w: missing volume identity at block %d", c.ErrCorrupt, i)
		}
		if filled(b, 0xff) {
			if e = s.erased(off+h.data, size-h.data); e != nil {
				return e
			}
			continue
		}
		v, e := decodeVID(b, i, size-h.data)
		if e != nil {
			return fmt.Errorf("%w: volume header %d", e, i)
		}
		if v.vol == layoutID {
			if s.tables[v.logical] != nil {
				return fmt.Errorf("%w: duplicated layout block", c.ErrCorrupt)
			}
			s.tables[v.logical] = &v
		} else {
			s.headers = append(s.headers, v)
		}
	}
	s.proof.ImageSeq = s.disk.seq
	s.proof.VIDOffset = s.disk.vid
	s.proof.DataOffset = s.disk.data
	return nil
}
func (s *scan) volume() (volume, error) {
	leb := s.opt.EraseSize - s.disk.data
	tableLen := min(maxVolumes, leb/tableSize) * tableSize
	var table []byte
	for _, v := range s.tables {
		if v == nil {
			continue
		}
		b, ok, e := s.read(v.block*s.opt.EraseSize+s.disk.data, tableLen)
		if e != nil {
			return volume{}, e
		}
		if !ok || !tableOK(b) {
			s.proof.BadTables = append(s.proof.BadTables, v.block)
			continue
		}
		if table != nil && !bytes.Equal(b, table) {
			return volume{}, fmt.Errorf("%w: disagreeing volume tables", c.ErrCorrupt)
		}
		table = b
		s.proof.GoodTables = append(s.proof.GoodTables, v.block)
	}
	if len(table) == 0 {
		return volume{}, fmt.Errorf("%w: no valid volume table", c.ErrCorrupt)
	}
	byID, e := volumes(table, leb, s.opt.MinIO)
	if e != nil {
		return volume{}, e
	}
	for _, h := range s.headers {
		v, ok := byID[h.vol]
		if !ok || v.kind != h.kind || v.pad != h.pad || h.logical >= v.reserved || h.used > v.reserved {
			return volume{}, fmt.Errorf("%w: volume record at block %d", c.ErrCorrupt, h.block)
		}
	}
	for _, v := range byID {
		if v.name == s.opt.Volume {
			if v.updating {
				return volume{}, fmt.Errorf("%w: interrupted volume update", c.ErrCorrupt)
			}
			return v, nil
		}
	}
	return volume{}, fmt.Errorf("%w: volume name", c.ErrGrant)
}
func (s *scan) refs(v volume, cfg flash.BlockLayout) ([]flash.BlockRef, []uint64, error) {
	var records []flash.BlockRef
	var keys []uint64
	counts := map[uint32]int{}
	unit := cfg.Unit
	if cfg.Length > int64(v.reserved)*unit {
		return nil, nil, c.ErrGrant
	}
	used := uint32(1 + (cfg.Length-1)/unit)
	if used > v.reserved || v.kind == dynamic && cfg.Length != int64(v.reserved)*unit {
		return nil, nil, c.ErrGrant
	}
	last := false
	for _, h := range s.headers {
		if h.vol != v.id {
			continue
		}
		if e := s.ctx.Err(); e != nil {
			return nil, nil, e
		}
		k := h.logical
		if v.kind == static {
			if h.used != used || int64(h.size) != min(unit, cfg.Length-int64(k)*unit) {
				return nil, nil, fmt.Errorf("%w: static size", c.ErrGrant)
			}
			last = last || k+1 == h.used
		}
		counts[k]++
		if counts[k] > 2 {
			return nil, nil, fmt.Errorf("%w: more than two owners", c.ErrCorrupt)
		}
		if counts[k] == 1 {
			keys = append(keys, uint64(k))
		}
		start := h.block * s.opt.EraseSize
		p := flash.BlockRef{Candidate: flash.Candidate{Key: flash.Key{Image: cfg.Image, Volume: cfg.Volume, Logical: uint64(k)}, Physical: h.block, Order: h.seq, Source: "dynamic-header", State: flash.Present}, Record: start + s.disk.vid, Address: start + s.disk.data}
		if v.kind == static || h.copied {
			b, ok, e := content.Exact(s.ctx, s.src, p.Address, int64(h.size))
			if e != nil {
				return nil, nil, e
			}
			switch {
			case !ok:
				p.Source = "data-unreadable"
				p.State = flash.Unavailable
			case digest(b) == h.crc:
				p.Source = "static-crc-ok"
				if h.copied {
					p.Source = "move-crc-ok"
				}
			case h.copied:
				p.Source = "move-crc-failed"
				p.State = flash.FailedMove
			default:
				p.Source = "static-crc-failed"
				p.State = flash.Unavailable
			}
		}
		records = append(records, p)
	}
	// Only an authenticated final static VID can establish the exact tail.
	if v.kind == static && !last {
		return nil, nil, fmt.Errorf("%w: unknown static tail", c.ErrCorrupt)
	}
	slices.Sort(keys)
	return records, keys, nil
}

func (s *scan) record(b *flash.Blocks, keys []uint64) error {
	p := &s.proof
	p.Missing = (p.Length-1)/p.BlockSize + 1
	for _, k := range keys {
		if e := s.ctx.Err(); e != nil {
			return e
		}
		choice, e := b.Decision(k)
		if e != nil {
			return e
		}
		result := "unavailable"
		switch choice.State {
		case flash.Present:
			result = "selected"
			p.Mapped++
			p.Missing--
			if choice.Reverted {
				result = "reverted"
				p.Reverted++
			}
		case flash.Conflict:
			result = "conflict"
			p.Conflicts++
		}
		if len(choice.Observed) == 1 && choice.State == flash.Present {
			continue
		}
		if len(p.Decisions) >= 256 {
			p.Truncated = true
			continue
		}
		item := c.UBIDecision{Logical: k, Result: result}
		for _, ref := range choice.Observed {
			item.Copies = append(item.Copies, c.UBICopy{Physical: ref.Physical, Sequence: ref.Order, Evidence: ref.Source, Selected: choice.State == flash.Present && choice.Winner.Physical == ref.Physical})
		}
		p.Decisions = append(p.Decisions, item)
	}
	s.h.Write([]byte(b.Descriptor().Version))
	p.MapsSHA256 = hex.EncodeToString(s.h.Sum(nil))
	return nil
}

// Open verifies every possible owner before making any address visible.
func Open(ctx context.Context, d c.ViewDescriptor, src content.View, opt c.UBIOptions) (content.View, c.UBIAssembly, error) {
	var zero c.UBIAssembly
	if ctx == nil || src == nil || d.ID == "" || d.Read.Offset != 0 || len(d.Parents) != 1 {
		return nil, zero, c.ErrGrant
	}
	pd := src.Descriptor()
	if !pd.Read.Valid() || pd.Read.Offset != 0 || pd.ID != d.Parents[0] || pd.Version == "" {
		return nil, zero, c.ErrGrant
	}
	if e := Validate(opt, pd.Read.Length, d.Read.Length); e != nil {
		return nil, zero, e
	}
	s := scan{ctx: ctx, src: src, opt: opt, h: sha256.New(), proof: c.UBIAssembly{View: d.ID, Input: pd.ID, Volume: opt.Volume, EraseSize: opt.EraseSize, Length: d.Read.Length}}
	if e := s.collect(); e != nil {
		return nil, zero, e
	}
	v, e := s.volume()
	if e != nil {
		return nil, zero, e
	}
	s.proof.VolumeID = v.id
	s.proof.Reserved = v.reserved
	s.proof.BlockSize = opt.EraseSize - s.disk.data - int64(v.pad)
	s.proof.Type = "dynamic"
	if v.kind == static {
		s.proof.Type = "static"
	}
	cfg := flash.BlockLayout{Image: fmt.Sprintf("%d", s.disk.seq), Volume: fmt.Sprintf("%d", v.id), Kind: "ubi-" + s.proof.Type, Unit: s.proof.BlockSize, Length: d.Read.Length}
	refs, keys, e := s.refs(v, cfg)
	if e != nil {
		return nil, zero, e
	}
	b, e := flash.NewBlocks(ctx, d.ID, src, cfg, refs)
	if e != nil {
		return nil, zero, e
	}
	if e = s.record(b, keys); e != nil {
		return nil, zero, e
	}
	return b, s.proof, nil
}
