package ntfs

import (
	"context"
	"math"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func unsigned(b []byte) uint64 {
	var v uint64
	for i := len(b) - 1; i >= 0; i-- {
		v = v<<8 | uint64(b[i])
	}
	return v
}
func signed(b []byte) int64 {
	shift := 64 - uint(8*len(b))
	return int64(unsigned(b)<<shift) >> shift
}
func appendRun(out []f.Run, r f.Run) []f.Run {
	if n := len(out); n > 0 {
		last := &out[n-1]
		if last.Unit == nil && r.Unit == nil && last.End() == r.Offset && last.State == r.State && last.Member == r.Member && last.Reason == r.Reason && (last.State != f.Data || last.Physical+last.Length == r.Physical) {
			last.Length += r.Length
			return out
		}
	}
	return append(out, r)
}
func (g geometry) decodeRuns(a attribute, member string) ([]f.Run, error) {
	return g.runList(a, member, false)
}

// Compressed attributes require the entire allocation map, including
// sparse markers beyond initialized data, before selecting file bytes.
func (g geometry) runList(a attribute, member string, full bool) ([]f.Run, error) {
	b := a.bytes
	if g.cluster <= 0 || !a.nonresident || len(b) < 64 || a.flags&0x4000 != 0 || (a.flags&0xff == 1) != full || u64(b, 16) != 0 {
		return nil, f.ErrCorrupt
	}
	if a.size == 0 {
		return nil, nil
	}
	at := int(u16(b, 32))
	last := u64(b, 24)
	if at < 64 || at >= len(b) || last >= uint64(math.MaxInt64/g.cluster) || a.size < 0 || a.initialized < 0 || a.initialized > a.size {
		return nil, f.ErrRange
	}
	var vcn, lcn int64
	var runs []f.Run
	for at < len(b) && b[at] != 0 {
		n, delta := int(b[at]&15), int(b[at]>>4)
		at++
		if n == 0 || n > 8 || delta > 8 || at+n+delta > len(b) {
			return nil, f.ErrCorrupt
		}
		count := unsigned(b[at : at+n])
		at += n
		if count == 0 || count > last+1-uint64(vcn) {
			return nil, f.ErrCorrupt
		}
		if delta != 0 {
			diff := signed(b[at : at+delta])
			at += delta
			if diff < -lcn || diff > math.MaxInt64-lcn {
				return nil, f.ErrRange
			}
			lcn += diff
			if lcn > g.limit/g.cluster || int64(count) > g.limit/g.cluster-lcn {
				return nil, f.ErrRange
			}
		} else if !full && a.flags&0x8000 == 0 {
			return nil, f.ErrCorrupt
		}
		begin := vcn * g.cluster
		vcn += int64(count)
		end := vcn * g.cluster
		if !full {
			end = min(end, a.initialized)
		}
		if end > begin {
			r := f.Run{Span: f.Span{Offset: begin, Length: end - begin}, State: f.Data, Member: member, Physical: lcn * g.cluster}
			if delta == 0 {
				r.State = f.Zero
				r.Member = ""
				r.Physical = 0
				r.Reason = "sparse run"
			}
			runs = appendRun(runs, r)
		}
	}
	if at == len(b) || uint64(vcn) != last+1 || vcn*g.cluster < a.size {
		return nil, f.ErrCorrupt
	}
	if !full && a.size > a.initialized {
		runs = appendRun(runs, f.Run{Span: f.Span{Offset: a.initialized, Length: a.size - a.initialized}, State: f.Zero, Reason: "beyond initialized data"})
	}
	return runs, nil
}

// resident converts corrected record positions into MFT file offsets. A
// sector tail in a resident stream actually resides inside the fixup array.
func (d *disk) resident(r record, a attribute) ([]f.Run, error) {
	off, end := a.valuePos, a.valuePos+int(a.size)
	if off < 0 || end > len(r.bytes) || r.stride < 512 {
		return nil, f.ErrRange
	}
	var runs []f.Run
	for off < end {
		stop := (off/r.stride + 1) * r.stride
		src := off
		if off >= stop-2 {
			src = r.usa + 2*(stop/r.stride) + off - (stop - 2)
		} else {
			stop -= 2
		}
		n := min(stop, end) - off
		physical := int64(r.number)*d.recordSize + int64(src)
		if d.mirrorUsed && r.number == 0 {
			runs = appendRun(runs, f.Run{Span: f.Span{Offset: int64(off - a.valuePos), Length: int64(n)}, State: f.Data, Member: d.m.ID, Physical: d.mirror + int64(src), Reason: "resident MFT mirror data"})
			off += n
			continue
		}
		for n > 0 {
			found := false
			for _, part := range d.mftRuns {
				if part.State != f.Data || physical < part.Offset || physical >= part.End() {
					continue
				}
				count := min(int64(n), part.End()-physical)
				out := f.Run{Span: f.Span{Offset: int64(off - a.valuePos), Length: count}, State: f.Data, Member: part.Member, Physical: part.Physical + (physical - part.Offset), Reason: "resident data"}
				runs = appendRun(runs, out)
				n -= int(count)
				off += int(count)
				physical += count
				found = true
				break
			}
			if !found {
				return nil, f.ErrGap
			}
		}
	}
	return runs, nil
}

type bitmap struct {
	view f.View
	buf  []byte
	base int64
}

func (b *bitmap) bit(ctx context.Context, n int64) (bool, error) {
	pos := n / 8
	if b.view == nil || n < 0 || pos >= b.view.Descriptor().Read.Length {
		return false, f.ErrRange
	}
	if pos < b.base || pos >= b.base+int64(len(b.buf)) {
		b.base = (pos / 4096) * 4096
		var ok bool
		var e error
		b.buf, ok, e = f.Exact(ctx, b.view, b.base, min(4096, b.view.Descriptor().Read.Length-b.base))
		if e != nil {
			return false, e
		}
		if !ok {
			b.buf = nil
			return false, f.ErrGap
		}
	}
	return b.buf[pos-b.base]&(1<<uint(n%8)) != 0, nil
}
func (d *disk) fileRuns(ctx context.Context, r record, a attribute) ([]f.Run, error) {
	if a.flags&^uint16(0x8001) != 0 {
		return nil, f.ErrCorrupt
	}
	if !a.nonresident {
		return d.resident(r, a)
	}
	if a.flags&1 != 0 {
		return d.compressed(ctx, r, a)
	}
	raw, e := d.decodeRuns(a, d.m.ID)
	if e != nil {
		return nil, e
	}
	var out []f.Run
	for _, part := range raw {
		if part.State != f.Data {
			out = appendRun(out, part)
			continue
		}
		out, e = d.appendAllocated(ctx, out, r, part)
		if e != nil {
			return nil, e
		}
	}
	return out, nil
}

func (d *disk) clusterUsable(ctx context.Context, r record, p int64) (bool, error) {
	if e := ctx.Err(); e != nil {
		return false, e
	}
	used, e := d.allocated.bit(ctx, p/d.cluster)
	if e != nil && e != f.ErrGap {
		return false, e
	}
	return e == nil && used == r.live() && p != 0, nil
}
func (d *disk) appendAllocated(ctx context.Context, out []f.Run, r record, part f.Run) ([]f.Run, error) {
	for at := int64(0); at < part.Length; at += d.cluster {
		p := part.Physical + at
		ok, e := d.clusterUsable(ctx, r, p)
		if e != nil {
			return nil, e
		}
		span := f.Run{Span: f.Span{Offset: part.Offset + at, Length: min(d.cluster, part.Length-at)}, Member: d.m.ID, Physical: p, State: f.Data}
		if !ok {
			span.State = f.Missing
			span.Member = ""
			span.Physical = 0
			span.Reason = "cluster allocation conflict or unknown"
		}
		out = appendRun(out, span)
		if len(out) > 32768 {
			return nil, f.ErrBudget
		}
	}
	return out, nil
}
