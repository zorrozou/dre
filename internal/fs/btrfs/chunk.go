package btrfs

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"sort"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

const (
	data     = 1
	system   = 2
	metadata = 4
	raid0    = 8
	raid1    = 16
	dup      = 32
	raid10   = 64
	raid1c3  = 512
	raid1c4  = 1024
)

type stripe struct {
	device   uint64
	uuid     uuid
	physical f.Span
}
type chunk struct {
	logical f.Span
	flags   uint64
	raw     []byte
	stripes []stripe
	mirrors []*f.AddressMap
}

// A stripe group has one or more adjacent copies per data column.
func geometry(profile uint64, n, sub int) (copies int, err error) {
	if n < 1 || n > maxDevices || sub < 0 || profile != raid10 && sub > 1 {
		return 0, bad
	}
	switch profile {
	case 0:
		if n == 1 {
			return 1, nil
		}
	case raid0:
		if n >= 2 {
			return 1, nil
		}
	case dup, raid1:
		if n == 2 {
			return 2, nil
		}
	case raid10:
		if n >= 4 && sub == 2 && n%sub == 0 {
			return sub, nil
		}
	case raid1c3:
		if n == 3 {
			return 3, nil
		}
	case raid1c4:
		if n == 4 {
			return 4, nil
		}
	default:
		return 0, unsupported
	}
	return 0, bad
}

func (d *disk) parseChunk(k key, p []byte) (chunk, error) {
	var c chunk
	if k.object != 256 || k.typ != 228 || len(p) < 48 || u64(p, 8) != 2 || int64(u32(p, 40)) != d.sector {
		return c, bad
	}
	n := int(u16(p, 44))
	if len(p) != 48+32*n {
		return c, bad
	}
	flags := u64(p, 24)
	switch flags & 7 {
	case data, system, metadata, data | metadata:
	default:
		return c, bad
	}
	copies, e := geometry(flags&^7, n, int(u16(p, 46)))
	if e != nil {
		return c, e
	}
	unit := int64(u64(p, 16))
	c = chunk{logical: f.Span{Offset: int64(k.offset), Length: int64(u64(p, 0))}, flags: flags, raw: p}
	width := int64(n / copies)
	if !c.logical.Valid() || unit != 65536 || c.logical.Offset%d.sector != 0 || c.logical.Length%(unit*width) != 0 {
		return chunk{}, bad
	}
	seen := map[uint64]bool{}
	size := c.logical.Length / width
	for i := 0; i < n; i++ {
		j := 48 + i*32
		s := stripe{device: u64(p, j), uuid: identifier(p, j+16), physical: f.Span{Offset: int64(u64(p, j+8)), Length: size}}
		if s.device == 0 || s.uuid == (uuid{}) || !s.physical.Valid() || s.physical.Offset < 1<<20 || s.physical.Offset%d.sector != 0 {
			return chunk{}, bad
		}
		if flags&dup != 0 && i > 0 && s.device != c.stripes[0].device || seen[s.device] && flags&dup == 0 {
			return chunk{}, bad
		}
		seen[s.device] = true
		if m, ok := d.members[s.device]; ok && (m.uuid != s.uuid || s.physical.End() > m.size) {
			return chunk{}, bad
		}
		c.stripes = append(c.stripes, s)
	}
	for r := 0; r < copies; r++ {
		section := f.Section{Logical: c.logical}
		if width > 1 {
			section.Unit = unit
		}
		for i := r; i < n; i += copies {
			s := c.stripes[i]
			col := f.Column{State: f.Missing, Reason: fmt.Sprintf("Btrfs device %d absent", s.device)}
			if m, ok := d.members[s.device]; ok {
				col = f.Column{State: f.Data, Member: m.source.ID, Physical: s.physical.Offset}
			}
			section.Columns = append(section.Columns, col)
		}
		m, err := d.vol.MapSections(fmt.Sprintf("chunk-%d-copy-%d", k.offset, r+1), c.logical, []f.Section{section})
		if err != nil {
			return chunk{}, err
		}
		c.mirrors = append(c.mirrors, m)
	}
	return c, nil
}

func validateChunks(chunks []chunk, devices map[uint64]device) error {
	if len(chunks) == 0 {
		return bad
	}
	slices.SortFunc(chunks, func(a, b chunk) int { return cmp.Compare(a.logical.Offset, b.logical.Offset) })
	var physical []stripe
	for i, c := range chunks {
		if i != 0 && chunks[i-1].logical.End() > c.logical.Offset {
			return bad
		}
		for _, s := range c.stripes {
			if devices != nil {
				dev, ok := devices[s.device]
				if !ok || s.uuid != dev.uuid || s.physical.End() > dev.size {
					return bad
				}
			}
			physical = append(physical, s)
		}
	}
	slices.SortFunc(physical, func(a, b stripe) int {
		return cmp.Or(cmp.Compare(a.device, b.device), cmp.Compare(a.physical.Offset, b.physical.Offset))
	})
	for i, s := range physical {
		if i > 0 && physical[i-1].device == s.device && physical[i-1].physical.End() > s.physical.Offset {
			return bad
		}
	}
	return nil
}

func (d *disk) bootstrap() error {
	p := []byte(d.system)
	var first []chunk
	for len(p) > 0 {
		if len(p) < 17+48 {
			return bad
		}
		n := 17 + 48 + 32*int(u16(p, 17+44))
		if n > len(p) {
			return bad
		}
		c, e := d.parseChunk(parseKey(p), p[17:n])
		if e != nil {
			return e
		}
		if c.flags&system == 0 {
			return bad
		}
		first = append(first, c)
		p = p[n:]
	}
	if err := validateChunks(first, nil); err != nil {
		return err
	}
	d.sections = first
	return nil
}

func (d *disk) loadChunks(ctx context.Context) error {
	if e := d.bootstrap(); e != nil {
		return fmt.Errorf("system chunks: %w", e)
	}
	devices := map[uint64]device{}
	ids := map[uuid]bool{}
	initial := map[int64][]byte{}
	for _, c := range d.sections {
		initial[c.logical.Offset] = c.raw
	}
	var full []chunk
	var total int64
	stripes := 0
	err := d.walk(ctx, 3, edge{address: d.chunks, gen: d.chunkGen, level: d.chunkLevel}, func(k key, x item) error {
		switch k.typ {
		case 216:
			v, e := parseDevice(x.raw, d.id, d.sector)
			if e != nil || k.object != 1 || v.id != k.offset || ids[v.uuid] || v.size > math.MaxInt64-total || uint64(len(devices)) >= d.devices {
				return bad
			}
			if m, ok := d.members[v.id]; ok && v != m.device {
				return bad
			}
			devices[v.id] = v
			ids[v.uuid] = true
			total += v.size
		case 228:
			if len(full) >= 16384 || stripes >= 65536 {
				return f.ErrBudget
			}
			c, e := d.parseChunk(k, x.raw)
			if e != nil {
				return e
			}
			if c.flags&system != 0 {
				if !bytes.Equal(initial[c.logical.Offset], c.raw) {
					return bad
				}
				delete(initial, c.logical.Offset)
			}
			full = append(full, c)
			stripes += len(c.stripes)
		default:
			return unsupported
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("chunk tree: %w", err)
	}
	if uint64(len(devices)) != d.devices || len(initial) != 0 || total != d.total {
		return bad
	}
	for id := range d.members {
		if _, ok := devices[id]; !ok {
			return bad
		}
	}
	if err := validateChunks(full, devices); err != nil {
		return err
	}
	d.sections = full
	return nil
}

// A single tree block or data sector must fit in one stripe. Never assemble
// fragments taken from different, individually unverified metadata copies.
func (d *disk) locations(ctx context.Context, w f.Span, kind uint64) ([]f.Run, error) {
	i := sort.Search(len(d.sections), func(i int) bool { return d.sections[i].logical.End() > w.Offset })
	if i == len(d.sections) || !d.sections[i].logical.Contains(w) || d.sections[i].flags&kind == 0 {
		return nil, bad
	}
	var out []f.Run
	for _, m := range d.sections[i].mirrors {
		err := m.Walk(ctx, w, func(r f.Run) error {
			if r.Span != w {
				return bad
			}
			out = append(out, r)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (d *disk) read(ctx context.Context, r f.Run) ([]byte, bool, error) {
	if r.State != f.Data {
		return nil, false, nil
	}
	m, ok := d.vol.Member(r.Member)
	if !ok || m.View == nil {
		return nil, false, bad
	}
	return f.Exact(ctx, m.View, r.Physical, r.Span.Length)
}
