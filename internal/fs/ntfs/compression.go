package ntfs

import (
	"context"
	"sort"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

const standardUnitClusters = 16

// A sparse suffix in a partially allocated compression unit represents
// space saved on disk. Its logical bytes come from the compressed prefix.
// Only an entirely sparse unit proves all-zero initialized file contents.
func (d *disk) compressionParts(a attribute) ([]f.Run, error) {
	b := a.bytes
	if len(b) < 72 || !a.nonresident || a.flags&0xff != 1 || a.flags&^uint16(0x8001) != 0 ||
		d.cluster < 512 || d.cluster > 4096 || d.cluster&(d.cluster-1) != 0 || u16(b, 34) != 4 ||
		u16(b, 32) < 72 || b[9] != 0 && (u16(b, 10) < 72 || int(u16(b, 10))+int(b[9])*2 > int(u16(b, 32))) {
		return nil, f.ErrCorrupt
	}
	frame := d.cluster * standardUnitClusters
	allocation := int64(u64(b, 40))
	if allocation < 0 || allocation%frame != 0 || allocation < a.size || a.size <= 0 || a.initialized < 0 || a.initialized > a.size {
		return nil, f.ErrCorrupt
	}
	parts, err := d.runList(a, d.m.ID, true)
	if err != nil {
		return nil, err
	}
	if len(parts) == 0 || parts[len(parts)-1].End() != allocation {
		return nil, f.ErrCorrupt
	}
	var stored int64
	var locations []f.Span
	for _, run := range parts {
		if run.State == f.Data {
			stored += run.Length
			locations = append(locations, f.Span{Offset: run.Physical, Length: run.Length})
		}
	}
	if stored != int64(u64(b, 64)) {
		return nil, f.ErrCorrupt
	}
	sort.Slice(locations, func(i, j int) bool { return locations[i].Offset < locations[j].Offset })
	for i := 1; i < len(locations); i++ {
		if locations[i-1].End() > locations[i].Offset {
			return nil, f.ErrCorrupt
		}
	}
	return parts, nil
}
func (d *disk) compressed(ctx context.Context, r record, a attribute) ([]f.Run, error) {
	parts, err := d.compressionParts(a)
	if err != nil {
		return nil, err
	}
	frame := d.cluster * standardUnitClusters
	var out []f.Run
	i := 0
	for start := int64(0); start < a.initialized; {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if i >= len(parts) {
			return nil, f.ErrCorrupt
		}
		end := start + frame
		w := f.Span{Offset: start, Length: min(end, a.initialized) - start}
		// Skip complete sparse frames in one operation even for a huge file.
		if p := parts[i]; p.State == f.Zero && p.End() >= end {
			end = p.End() / frame * frame
			w.Length = min(end, a.initialized) - start
			out = appendRun(out, f.Run{Span: w, State: f.Zero, Reason: "sparse compression units"})
			if p.End() == end {
				i++
			}
			start = end
			continue
		}
		var inputs []f.EncodedRange
		sparse, invalid := false, false
		for pos := start; pos < end; {
			if i >= len(parts) {
				return nil, f.ErrCorrupt
			}
			p := parts[i]
			if p.Offset > pos || p.End() <= pos {
				return nil, f.ErrCorrupt
			}
			next := min(p.End(), end)
			if p.State == f.Zero {
				sparse = true
			} else if sparse {
				invalid = true
			} else {
				inputs = append(inputs, f.EncodedRange{Member: p.Member, Physical: p.Physical + (pos - p.Offset), Length: next - pos})
			}
			if next == p.End() {
				i++
			}
			pos = next
		}
		if invalid || len(inputs) == 0 {
			out = appendRun(out, f.Run{Span: w, State: f.Missing, Reason: "invalid NTFS compression unit allocation order"})
		} else if !sparse {
			// Uncompressed bytes keep their own per-cluster failure domains.
			pos := start
			for _, p := range inputs {
				if pos >= w.End() {
					break
				}
				var e error
				piece := f.Run{Span: f.Span{Offset: pos, Length: min(w.End()-pos, p.Length)}, State: f.Data, Member: p.Member, Physical: p.Physical}
				out, e = d.appendAllocated(ctx, out, r, dataAttr, piece)
				if e != nil {
					return nil, e
				}
				pos += p.Length
			}
		} else {
			blocked := ""
			for _, p := range inputs {
				for k := int64(0); k < p.Length; k += d.cluster {
					reason, e := d.clusterIssue(ctx, r, dataAttr, p.Physical+k)
					if e != nil {
						return nil, e
					}
					if reason != "" {
						blocked = reason
						break
					}
				}
				if blocked != "" {
					break
				}
			}
			if blocked != "" {
				out = appendRun(out, f.Run{Span: w, State: f.Missing, Reason: "NTFS compressed input: " + blocked})
			} else {
				u := &f.Unit{Codec: "lznt1", Inputs: inputs, DecodedSize: frame, Align: d.cluster}
				if w.Length < frame {
					u.MinDecoded = w.Length
				}
				out = appendRun(out, f.Run{Span: w, State: f.Decoded, Unit: u})
			}
		}
		if len(out) > 32768 {
			return nil, f.ErrBudget
		}
		start = end
	}
	if a.initialized < a.size {
		out = appendRun(out, f.Run{Span: f.Span{Offset: a.initialized, Length: a.size - a.initialized}, State: f.Zero, Reason: "beyond initialized data"})
	}
	if len(out) > 32768 {
		return nil, f.ErrBudget
	}
	return out, nil
}
