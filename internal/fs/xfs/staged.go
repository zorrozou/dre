package xfs

import (
	"bytes"
	"context"
	"fmt"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

// Some files have a committed, linked empty inode before their first
// data allocation. Only consume one such image, from the very same
// incarnation, with neither a retained allocation nor an attribute body.
// An older nonempty version is never a substitute for the linked image.
func beforeAllocation(h []inode) ([]inode, uint64) {
	if len(h) < 3 || len(h) > 11 {
		return h, 0
	}
	init, full := h[len(h)-1], h[len(h)-2]
	if !init.releaseMapped || init.number == 0 || init.lsn == 0 || init.lsn >= full.lsn ||
		init.mode != regular || init.format != extents || init.links != 1 || init.realtime ||
		init.size != 0 || init.count != 0 || init.forkBlocks != 0 || len(init.body) != 0 ||
		init.gen == 0 || init.birth == 0 || init.number != full.number || init.gen != full.gen || init.birth != full.birth ||
		!full.releaseMapped || full.mode != regular || full.format != extents || full.links != 1 ||
		full.realtime || full.size <= 0 || full.count == 0 || full.count > 21 || full.forkBlocks < full.count ||
		uint64(len(full.body)) != 16*full.count {
		return h, 0
	}
	return h[:len(h)-1], init.lsn
}

// The first linked mapping can be a reservation. Every record must
// transition from unwritten to written, with all remaining bytes
// identical. This deliberately excludes partial conversions, growth,
// relocation, gaps and repeated linked images.
func stagedFork(h []inode) ([]inode, uint64, uint64) {
	h, empty := beforeAllocation(h)
	if len(h) < 3 || len(h) > 11 {
		return h, empty, 0
	}
	unwritten, full := h[len(h)-1], h[len(h)-2]
	if unwritten.number == 0 || unwritten.number != full.number || unwritten.gen == 0 || unwritten.gen != full.gen ||
		unwritten.birth == 0 || unwritten.birth != full.birth || unwritten.lsn == 0 || unwritten.lsn >= full.lsn ||
		unwritten.mode != regular || full.mode != regular || unwritten.realtime || full.realtime ||
		unwritten.links != 1 || full.links != 1 || unwritten.format != extents || full.format != extents ||
		!unwritten.releaseMapped || !full.releaseMapped || unwritten.forkBlocks < unwritten.count ||
		unwritten.forkBlocks != full.forkBlocks || unwritten.count == 0 || unwritten.count > 21 || unwritten.count != full.count ||
		unwritten.size <= 0 || unwritten.size != full.size || len(unwritten.body) != len(full.body) ||
		uint64(len(full.body)) != 16*full.count {
		return h, empty, 0
	}
	for i := 0; i < len(full.body); i += 16 {
		if full.body[i]&0x80 != 0 || unwritten.body[i] != (full.body[i]|0x80) || !bytes.Equal(unwritten.body[i+1:i+16], full.body[i+1:i+16]) {
			return h, empty, 0
		}
	}
	return h[:len(h)-1], empty, unwritten.lsn
}

// Keep unwritten reservations distinct from metadata. Only this
// candidate, version and exact extent may justify the conversion.
func preallocation(in inode, at uint64, span f.Span) string {
	return fmt.Sprintf("%s/%016x/%x/%x", owner(in), at, span.Offset, span.Length)
}
func ownReservation(v u.Observation, key string, w f.Span) bool {
	return key != "" && v.Kind == u.Reserved && v.Confirmed && v.Source == "XFS unwritten extent" && v.Owner == key && v.Span == w
}

// A gap between chunk creation and file creation is acceptable only
// with positive allocation evidence. The observation has to cover the
// complete physical run at the allocation LSN. Only a matching
// preallocation may coincide with group creation. Reject intervening use,
// a partial change, a metadata target or a duplicate claim. The normal
// retirement checks cover the other end of the interval.
func (a *dataRelease) assigned(ctx context.Context, d *disk, w f.Span, since, linked uint64) error {
	return a.assignedTo(ctx, d, w, since, linked, "")
}
func (a *dataRelease) assignedTo(ctx context.Context, d *disk, w f.Span, since, linked uint64, token string) error {
	return a.assignedReservations(ctx, d, w, since, linked, singleReservation(token))
}
func (a *dataRelease) assignedReservations(ctx context.Context, d *disk, w f.Span, since, linked uint64, keys reservationKeys) error {
	if len(keys) > 21 || a == nil || a.invalid || a.idx == nil || d.block <= 0 || d.agblocks <= 0 || since == 0 || linked < since || linked == since && len(keys) == 0 || !w.Valid() || w.End() > d.m.Size || w.Offset%d.block != 0 || w.Length%d.block != 0 {
		return f.ErrGap
	}
	ag := w.Offset / d.block / d.agblocks
	if !a.images[spaceImage{ag, linked}] {
		return f.ErrGap
	}
	seen := false
	var matched uint32
	steps := 0
	err := a.idx.Visit(ctx, d.m.View.Descriptor(), w, func(_ int, v u.Observation) error {
		steps++
		if steps > 4096 {
			return f.ErrGap
		}
		if bit := keys.match(v, w); bit != 0 {
			if matched&bit != 0 {
				return f.ErrGap
			}
			matched |= bit
			return nil
		}
		if v.Kind == u.Reserved || !v.Confirmed || v.At.Timeline != "xlog/"+d.id {
			return f.ErrGap
		}
		if v.At.Order < since || v.At.Order > linked {
			return nil
		}
		if seen || v.At.Order != linked || v.Kind != u.Claimed || v.Span != w {
			return f.ErrGap
		}
		seen = true
		return nil
	})
	if err != nil {
		return err
	}
	if !seen || matched != (uint32(1)<<uint(len(keys)))-1 {
		return f.ErrGap
	}
	return nil
}
