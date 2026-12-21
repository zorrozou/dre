package btrfs

import (
	"context"
	"fmt"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Btrfs frames contain independent LZO1X streams. Keep the envelope
// interpretation here. Only complete compressed streams go to fsdriver.
// Layout: https://github.com/torvalds/linux/blob/master/fs/btrfs/lzo.c
const lzoFeature = 1 << 3

// A bit in gaps marks an entire stored sector with no usable copy.
// Unknown length headers end the walk. Never search the unknown suffix
// for a plausible next header. Known structural contradictions invalidate
// the frame. The raw contents at missing positions are not evidence.
func lzoSegments(raw []byte, sector, ram int64, gaps uint32, inline bool) ([]f.Span, error) {
	size := int64(len(raw))
	if sector < 4096 || sector > 65536 || !power(sector) || ram <= 0 || ram > 128<<10 || size < 13 || size > 128<<10 {
		return nil, bad
	}
	if inline {
		if size > sector || ram > sector || gaps != 0 {
			return nil, bad
		}
	} else if size%sector != 0 || ram%sector != 0 || gaps>>(size/sector) != 0 {
		return nil, bad
	}
	if gaps&1 != 0 {
		return nil, nil
	}
	total := int64(le.Uint32(raw))
	count := (ram + sector - 1) / sector
	if total < 4+9*count || total > size || inline && total != size || size-total >= sector {
		return nil, bad
	}
	// A regular frame can end part way through the last stored sector.
	if total < size && gaps&(1<<(total/sector)) == 0 {
		for _, b := range raw[total:] {
			if b != 0 {
				return nil, bad
			}
		}
	}
	at := int64(4)
	var spans []f.Span
	for i := int64(0); i < count; i++ {
		if at > total-(count-i)*9 || sector-at%sector < 4 {
			return nil, bad
		}
		if gaps&(1<<(at/sector)) != 0 {
			return spans, nil
		}
		n := int64(le.Uint32(raw[at:]))
		at += 4
		if n < 5 || n > sector+sector/16+69 || n > total-at {
			return nil, bad
		}
		spans = append(spans, f.Span{Offset: at, Length: n})
		at += n
		// A length word may not straddle a sector. Writers can also
		// include this short fill after the final stream.
		if spare := sector - at%sector; spare < 4 && at < total {
			if spare > total-at {
				return nil, bad
			}
			if gaps&(1<<(at/sector)) == 0 {
				for _, b := range raw[at : at+spare] {
					if b != 0 {
						return nil, bad
					}
				}
			}
			at += spare
		}
	}
	if at != total {
		return nil, bad
	}
	return spans, nil
}

func (m *mapper) lzoInline(w f.Span, x extent) error {
	raw := x.raw[21:]
	sector := m.d.sector
	spans, e := lzoSegments(raw, sector, w.Length, 0, true)
	if e != nil || len(spans) != 1 {
		return m.put(w, f.Missing, "invalid inline Btrfs LZO frame")
	}
	input, e := f.SliceEncoded([]f.EncodedRange{{Member: x.member, Physical: x.physical + 21, Length: int64(len(raw))}}, spans[0])
	if e != nil {
		return bad
	}
	u := &f.Unit{Codec: "lzo1x", Inputs: input, DecodedSize: sector, MinDecoded: w.Length, ZeroTail: true}
	return m.add(f.Run{Span: w, State: f.Decoded, Unit: u})
}

func (m *mapper) lzoExtent(ctx context.Context, w f.Span, disk, length, ram, shift int64) error {
	sector := m.d.sector
	if length <= 0 || length > 128<<10 || ram <= 0 || ram > 128<<10 || ram%sector != 0 || length%sector != 0 || shift < 0 || shift%sector != 0 || shift > ram-w.Length {
		return m.put(w, f.Missing, "invalid regular Btrfs LZO geometry")
	}
	raw := make([]byte, length)
	parts := make([]f.EncodedRange, length/sector)
	var gaps uint32
	for i := range parts {
		if err := ctx.Err(); err != nil {
			return err
		}
		off := int64(i) * sector
		r, e := m.readSector(ctx, disk+off, raw[off:off+sector])
		if e != nil {
			return e
		}
		if r.State != f.Data {
			gaps |= 1 << i
			continue
		}
		parts[i] = f.EncodedRange{Member: r.Member, Physical: r.Physical, Length: sector}
	}
	spans, e := lzoSegments(raw, sector, ram, gaps, false)
	if e != nil {
		return m.put(w, f.Missing, "invalid regular Btrfs LZO frame")
	}
	for off := int64(0); off < w.Length; off += sector {
		i := (off + shift) / sector
		slice := f.Span{Offset: w.Offset + off, Length: min(sector, w.Length-off)}
		if i >= int64(len(spans)) {
			slice.Length = w.Length - off
			return m.put(slice, f.Missing, fmt.Sprintf("Btrfs LZO frame %d lost length information", disk))
		}
		src := spans[i]
		first, last := src.Offset/sector, (src.End()-1)/sector
		present := true
		for j := first; j <= last; j++ {
			if gaps&(1<<j) != 0 {
				present = false
			}
		}
		if !present {
			if err := m.put(slice, f.Missing, fmt.Sprintf("Btrfs LZO frame %d missing input sector", disk)); err != nil {
				return err
			}
			continue
		}
		src.Offset -= first * sector
		inputs, e := f.SliceEncoded(parts[first:last+1], src)
		if e != nil {
			return bad
		}
		unit := &f.Unit{Codec: "lzo1x", Inputs: inputs, DecodedSize: sector}
		if (i+1)*sector == ram && slice.Length < sector {
			unit.MinDecoded = slice.Length
		}
		if err := m.add(f.Run{Span: slice, State: f.Decoded, Unit: unit}); err != nil {
			return err
		}
	}
	return nil
}
