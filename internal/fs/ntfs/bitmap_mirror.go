package ntfs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// A volume mirror is never an allocation authority for another scan.
// No Allocation or AllocationHistory methods are exposed on this driver.
type bitmapMirrorDriver struct{ directoryPages bool }

func (bitmapMirrorDriver) Spec() f.Spec         { return Driver{}.Spec() }
func (bitmapMirrorDriver) Features() f.Features { return Driver{}.Features() }
func (bitmapMirrorDriver) Probe(ctx context.Context, v f.Volume) (f.Probe, error) {
	return Driver{}.Probe(ctx, v)
}
func (op bitmapMirrorDriver) Open(ctx context.Context, v f.Volume, p f.Probe) (f.Scanner, error) {
	return openPrimary(ctx, v, p, op.directoryPages, true)
}

type bitmapReplacement struct {
	item   record
	reason string
}

type recordWitness struct {
	seen, missing      int64
	nonzero, different bool
}

// Record only exact matches against the physical copy. In particular,
// do not borrow individual bytes from the two update sequence arrays.
func (w *recordWitness) observe(p f.Piece, off int64, mirror []byte) error {
	if off < 0 || !p.Span.Valid() || p.Offset < off || p.Offset-off != w.seen || p.End()-off > int64(len(mirror)) {
		return f.ErrCorrupt
	}
	switch p.State {
	case f.Missing, f.Unreadable:
		if len(p.Bytes) != 0 {
			return f.ErrCorrupt
		}
		w.missing += p.Length
	case f.Zero, f.Data, f.Rebuilt, f.Decoded:
		if int64(len(p.Bytes)) != p.Length {
			return f.ErrCorrupt
		}
		if len(bytes.Trim(p.Bytes, "\x00")) != 0 {
			if p.State == f.Zero {
				return f.ErrCorrupt
			}
			w.nonzero = true
		}
		if !bytes.Equal(p.Bytes, mirror[w.seen:p.End()-off]) {
			w.different = true
		}
	default:
		return f.ErrCorrupt
	}
	w.seen = p.End() - off
	return nil
}

func (w recordWitness) reason(size int64) (string, error) {
	if size < 512 || w.seen != size || w.missing < 0 || w.missing > size {
		return "", f.ErrCorrupt
	}
	if w.missing == 0 && !w.nonzero {
		return "blank primary record", nil
	}
	if w.missing > 0 && !w.different {
		return fmt.Sprintf("unavailable primary bytes %d, all surviving bytes agree", w.missing), nil
	}
	return "", fmt.Errorf("%w: readable or conflicting NTFS volume bitmap record", f.ErrCorrupt)
}

// Use the mirror only for a blank or unavailable slot. The allocation
// map is provisional until confirmSystem proves its role and checks
// the full mirror extent, the primary root pairs and allocation bits.
func (d *disk) mirroredBitmap(ctx context.Context) (*bitmapReplacement, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	n := d.recordSize
	if n < 512 || n > 65536 || d.cluster/n < 7 || d.count < 16 || d.mirror <= 0 || d.mirror > d.limit-d.cluster || d.mirrorUsed {
		return nil, fmt.Errorf("%w: NTFS bitmap mirror not available", f.ErrCorrupt)
	}
	at := d.mirror + 6*n
	raw, ok, e := f.Exact(ctx, d.m.View, at, n)
	if e != nil {
		return nil, e
	}
	if !ok {
		return nil, f.ErrGap
	}
	r, e := parse(raw, 6, d.geometry)
	if e != nil {
		return nil, e
	}
	if r.usa < 48 || u32(r.bytes, 44) != 6 || r.flags != 1 || r.seq == 0 || r.base != 0 {
		return nil, f.ErrCorrupt
	}
	ids := make(map[uint16]bool)
	for _, a := range r.attrs {
		if ids[a.instance] || a.name != "" || a.flags != 0 {
			return nil, f.ErrCorrupt
		}
		ids[a.instance] = true
	}
	if r.unlisted() {
		// No resident payload is inferred at the primary slot. A conventional
		// bitmap has two identifying attributes and a single external stream.
		std, ok := uniqueSystemAttribute(r, 0x10)
		data, found := uniqueSystemAttribute(r, dataAttr)
		if len(r.attrs) != 3 || !ok || std.nonresident || len(std.bytes) < 48 || !found || !data.nonresident || u16(data.bytes, 34) != 0 {
			return nil, f.ErrCorrupt
		}
	}
	var w recordWitness
	off := 6 * n
	e = d.table.Read(ctx, f.Span{Offset: off, Length: n}, func(p f.Piece) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return w.observe(p, off, raw)
	})
	if e != nil {
		return nil, e
	}
	why, e := w.reason(n)
	if e != nil {
		return nil, e
	}
	return &bitmapReplacement{item: r, reason: fmt.Sprintf("record 6 from NTFS mirror at %d, %d bytes, SHA256 %x, %s", at, n, sha256.Sum256(raw), why)}, nil
}
