package ext4

import (
	"context"
	"fmt"
	"strconv"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

func (d *disk) reserveOrphanLog(sb []byte, log []f.Run) error {
	if len(sb) != 1024 || !d.metadata || d.orphanFile == 0 || d.orphanFile == d.journalInode || u32(sb, 100)&0x100 != 0 || u32(sb, 576) != 0 || u32(sb, 580) != 0 || u32(sb, 0x26c) != 0 {
		return fmt.Errorf("%w: unsupported prior orphan geometry", f.ErrCorrupt)
	}
	// Exclude every log extent from ordinary file claims, including
	// unreferenced slots and pages which did not survive the reformat.
	for _, r := range log {
		for j := int64(0); j < r.Length; j += d.block {
			d.reservedBlocks[(r.Physical+j)/d.block] = true
		}
	}
	return nil
}
func (o *formerVolume) recoverOrphans(ctx context.Context, d *disk, sb []byte, log []f.Run, list *f.ObjectList) error {
	if o.target != nil || o.initial != nil || o.unmount {
		return f.ErrCorrupt
	}
	if e := d.reserveOrphanLog(sb, log); e != nil {
		return e
	}
	switch o.current.Spec().Name {
	case "exfat", "ntfs", "fat":
	default:
		return fmt.Errorf("%w: replacement filesystem needs additional transaction checks", f.ErrCorrupt)
	}
	w := &orphanWalk{d: d}
	return o.orphanFiles(ctx, w, list)
}

func (o *formerVolume) orphanFiles(ctx context.Context, w *orphanWalk, list *f.ObjectList) error {
	d := w.d
	members, e := w.members(ctx)
	if e != nil {
		return e
	}
	proof := f.Finding{Check: "prior orphan file", Result: "checked", Reason: fmt.Sprintf("%d independent backup headers, checked table locations, list inode %d and all checksummed list pages, %d entries", len(o.header.Copies), d.orphanFile, len(members))}
	snapshot := "prior-orphan"
	if w.tx != nil {
		snapshot = fmt.Sprintf("prior-orphan-jbd2-%d", w.tx.sequence)
		proof = w.tx.proof(w, len(members))
	}
	list.Issues = append(list.Issues, proof)
	type file struct {
		n      uint32
		obj    f.Object
		inline f.Span
	}
	var files []file
	lo, hi := d.member.Size, int64(0)
	invalid := 0
	for _, entry := range members {
		if e := ctx.Err(); e != nil {
			return e
		}
		n := entry.n
		in, e := w.readInode(ctx, n)
		var runs []f.Run
		if e == nil && in.kind == modeFile {
			runs, e = w.mapping(ctx, in)
			// A linked file can still be on the list during truncation. Keep
			// its claims for conflict checking but never publish this file.
			if e == nil && in.links != 0 {
				e = f.ErrCorrupt
			}
		} else if e == nil {
			e = f.ErrCorrupt
		}
		if e != nil {
			if !isolated(e) {
				return e
			}
			if invalid < 16 {
				list.Issues = append(list.Issues, f.Finding{Check: "prior orphan member", Result: "unavailable", Reason: fmt.Sprintf("inode %d: unconfirmed unlinked regular file or invalid mapping (%v)", n, e)})
			}
			invalid++
			continue
		}
		obj := f.Object{Key: f.Key{Volume: d.id, Object: strconv.FormatUint(uint64(n), 10), Generation: strconv.FormatUint(uint64(in.gen), 10), Snapshot: snapshot}, Status: f.Historical, Size: in.size, Runs: runs, Evidence: []f.Finding{
			list.Issues[0], proof, {Check: "prior orphan membership", Result: "listed", Reason: entry.where},
			{Check: "prior inode", Result: "checked", Reason: fmt.Sprintf("unlinked regular inode %d, generation %d at member offset %d, CRC32C checked", n, in.gen, in.loc)},
		}}
		if w.tx != nil {
			obj.Evidence = append(obj.Evidence, w.tx.where(d, in))
		}
		if o.target != nil {
			// All valid entries contribute claims even if a different member
			// was selected. Never read any unselected file's payload.
			if n != o.target.num || in.gen != o.target.generation || in.size != o.target.File.Size || in.flags&(inlineFlag|extentFlag) != extentFlag {
				continue
			}
			obj.RequireDigest = true
		}
		entryFile := file{n: n, obj: obj}
		if in.flags&inlineFlag != 0 && in.size > 0 {
			entryFile.inline = f.Span{Offset: in.loc, Length: d.inodeSize}
			lo = min(lo, in.loc)
			hi = max(hi, in.loc+d.inodeSize)
		}
		files = append(files, entryFile)
		for _, r := range runs {
			if r.State == f.Data {
				lo = min(lo, r.Physical)
				hi = max(hi, r.Physical+r.Length)
			}
		}
	}
	if invalid > 0 {
		list.Issues = append(list.Issues, f.Finding{Check: "prior orphan members", Result: "unavailable", Reason: fmt.Sprintf("%d of %d members excluded", invalid, len(members))})
	}
	conflicts, e := w.conflicts(ctx)
	if e != nil {
		return e
	}
	var index *u.PriorMap
	if hi > lo && o.target == nil {
		q := u.Query{Member: o.m.ID, Span: f.Span{Offset: lo, Length: hi - lo}}
		if o.initial != nil {
			index, e = o.initial.Provisional(ctx, o.vol, q, o.prior, 1<<19)
		} else {
			index, e = u.PreparePrior(ctx, o.current, o.vol, q, o.prior, 1<<19)
		}
		if e != nil {
			return e
		}
		if index.Probe() != o.currentProbe {
			return f.ErrCorrupt
		}
	}
	for _, a := range files {
		obj := a.obj
		if why := conflicts[a.n]; why != "" {
			obj.Unresolved = why
			obj.Runs = nil
			if obj.Size > 0 {
				obj.Runs = []f.Run{{Span: f.Span{Length: obj.Size}, State: f.Missing, Reason: why}}
			}
			obj.Evidence = append(obj.Evidence, f.Finding{Check: "prior ownership", Result: "conflict", Reason: why})
		} else if o.target != nil {
			if e = o.orphanDigest(ctx, &obj); e != nil {
				return e
			}
		} else if a.inline.Valid() && index.ReservedPadding(a.inline) {
			obj.Evidence = append(obj.Evidence, f.Finding{Check: "replacement allocation", Result: "reserved alignment padding", Reason: "entire prior inode including inline data passes CRC32C between verified current table and data areas, not an allocatable cluster"})
		} else if e = o.checkOrphanData(ctx, index, &obj); e != nil {
			return e
		}
		if (w.tx != nil || o.home) && obj.Size != 0 && o.target == nil {
			obj.RequirePartial = true
			obj.Evidence = append(obj.Evidence, f.Finding{Check: "prior membership", Result: "partial review", Reason: "prior membership is not proof of surviving payload, external verification required"})
		}
		list.Objects = append(list.Objects, obj)
	}
	return nil
}

// Keep logical holes separate from current occupancy. Present data after
// a conflict retains its original logical offset, never zero-fill a gap.
func (o *formerVolume) checkOrphanData(ctx context.Context, index *u.PriorMap, obj *f.Object) error {
	in := u.PriorFile{Key: obj.Key, Size: obj.Size}
	for _, r := range obj.Runs {
		if r.State == f.Data {
			in.Extents = append(in.Extents, u.PriorExtent{Span: r.Span, Physical: r.Physical})
		} else if r.State != f.Zero {
			return f.ErrCorrupt
		}
	}
	if len(in.Extents) == 0 {
		obj.Evidence = append(obj.Evidence, f.Finding{Check: "prior payload", Result: "no data blocks", Reason: "checked empty inode or explicit sparse mapping"})
		return nil
	}
	if len(in.Extents) > 4096 {
		return f.ErrBudget
	}
	a, e := index.Assess(ctx, o.vol, o.m.ID, in)
	if e != nil {
		return e
	}
	out := mapper{d: &disk{member: o.m}, in: inode{size: obj.Size}}
	var unknown, initial int64
	for _, s := range a.Segments {
		if e = ctx.Err(); e != nil {
			return e
		}
		if s.Offset != out.cursor {
			return f.ErrCorrupt
		}
		switch {
		case s.Physical < 0:
			e = out.push(s.End(), 0, f.Zero, "explicit prior sparse or unwritten range")
		case s.Disposition == u.InitialFree:
			if (!o.checkpoint && !o.home) || o.initial == nil || o.target != nil {
				return f.ErrCorrupt
			}
			initial += s.Length
			e = out.push(s.End(), s.Physical, f.Data, "initially free, history unknown")
		case s.Disposition == u.VerifyContent:
			e = out.push(s.End(), s.Physical, f.Data, "prior file mapping")
		default:
			if s.Disposition == u.Unresolved {
				unknown += s.Length
			}
			e = out.push(s.End(), 0, f.Missing, "replacement volume: "+s.Disposition)
		}
		if e != nil {
			return e
		}
	}
	if out.cursor != obj.Size {
		return f.ErrCorrupt
	}
	obj.Runs = out.runs
	result := "no recorded conflict"
	if initial > 0 {
		result = "initial allocation only"
		obj.Evidence = append(obj.Evidence, f.Finding{Check: "current allocation history", Result: "unknown", Reason: fmt.Sprintf("%d initially free bytes without verified history", initial)})
	}
	if a.CurrentUse+a.HistoryUse+unknown != 0 {
		result = "incomplete"
	}
	obj.Evidence = append(obj.Evidence, f.Finding{Check: "replacement allocation", Result: result, Reason: fmt.Sprintf("%s %s: %d bytes to verify, %d occupied, %d historical use, %d unknown, prior bytes not independently authenticated", o.current.Spec().Name, o.currentProbe.VolumeID, a.VerifyContent, a.CurrentUse, a.HistoryUse, unknown)})
	return nil
}
