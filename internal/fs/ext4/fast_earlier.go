package ext4

import (
	"bytes"
	"context"
	"fmt"
	"strconv"

	"github.com/zorrozou/dre/internal/fs/ext4/fast"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// The pre-FC identity must be present in the active ordinary commits.
// A valid home page alone does not tie an old name to this transaction.
func (x *fastScan) witness(block int64) (change, error) {
	h := x.r.h
	updates := h.byBlock[uint64(block)]
	if len(updates) == 0 || updates[0].order >= x.r.log.Pending {
		return change{}, f.ErrGap
	}
	c := updates[0]
	if revoke, found := h.revoked[uint64(block)]; found && revoke <= c.order {
		return change{}, f.ErrCorrupt
	}
	return c, nil
}

func (x *fastScan) earlierProof(ctx context.Context, p *fastFile) (f.Finding, error) {
	var empty f.Finding
	d := x.s.d
	in := p.base
	if !d.filetype || !identity(in).matches(p.latest) || p.dead <= p.last || p.count != 0 {
		return empty, f.ErrCorrupt
	}
	group := d.groupsData[(int64(in.num)-1)/d.ipg]
	if _, e := x.witness(group.inodeMap); e != nil {
		return empty, fmt.Errorf("earlier inode bitmap: %w", e)
	}
	c, e := x.witness(in.loc / d.block)
	if e != nil {
		return empty, fmt.Errorf("earlier inode page: %w", e)
	}
	root, e := d.inodeAt(ctx, 2)
	if e != nil {
		return empty, e
	}
	if root.size != d.block {
		return empty, f.ErrCorrupt
	}
	runs, e := d.mapping(ctx, root)
	if e != nil {
		return empty, e
	}
	if len(runs) != 1 || runs[0].State != f.Data || runs[0].Length != d.block {
		return empty, f.ErrCorrupt
	}
	dir, e := x.witness(runs[0].Physical / d.block)
	if e != nil {
		return empty, fmt.Errorf("earlier directory page: %w", e)
	}
	// Every original name must be accounted for, including hard links.
	// Ignore deleted rows in directory slack and incomplete paths.
	count := 0
	for _, l := range x.s.links[in.num] {
		if !l.Proven {
			continue
		}
		if l.Parent != "2" {
			return empty, f.ErrCorrupt
		}
		count++
	}
	if count != int(in.links) {
		return empty, fmt.Errorf("earlier directory names: %w", f.ErrCorrupt)
	}
	tx := x.r.h.index.Transactions
	text := fmt.Sprintf("inode %d generation %d, transaction %d log block %d, root directory transaction %d log block %d, %d original names, %d inode updates ending at %d, final unlink in group ending at %d, sequence %d", in.num, in.gen, tx[c.order].Sequence, c.ref.LogBlock, tx[dir.order].Sequence, dir.ref.LogBlock, count, p.updates, p.last, p.dead, x.stream.Sequence)
	return f.Finding{Check: "ext4 fast commit", Result: "sealed", Reason: text}, nil
}

func (x *fastScan) earlier(ctx context.Context, p *fastFile, targeted bool) (f.Object, error) {
	in := p.latest
	proof, e := x.earlierProof(ctx, p)
	if e != nil {
		return f.Object{}, e
	}
	obj := f.Object{Key: f.Key{Volume: x.s.d.id, Object: strconv.FormatUint(uint64(in.num), 10), Generation: strconv.FormatUint(uint64(in.gen), 10), Snapshot: fmt.Sprintf("fc-prior-%08x-%d", x.stream.Sequence, p.dead)}, Status: f.Historical, Size: in.size, Evidence: []f.Finding{proof}}
	obj.Links = []f.Link{f.Named(f.Link{Parent: "2", Visibility: f.Deleted, Reason: "last historical name removed after ordinary commit"}, p.deleted)}
	if in.flags&inlineFlag != 0 {
		return x.earlierInline(ctx, p, obj)
	}
	return x.earlierExtents(ctx, p, obj, targeted)
}

// Authenticate every intermediate version, including versions later
// superseded. An earlier suffix may corroborate a checksum but is never
// treated as present in a short record or exported as its body.
func (x *fastScan) rewrite(p *fastFile, in inode, tags []fast.Record) error {
	d := x.s.d
	if p.base.flags&(extentFlag|inlineFlag) != in.flags&(extentFlag|inlineFlag) {
		return f.ErrCorrupt
	}
	if int64(len(in.bytes)) < d.inodeSize {
		copyForCheck := append(bytes.Clone(in.bytes), p.base.bytes[len(in.bytes):]...)
		if _, e := d.decodeInode(int64(in.num), in.loc, copyForCheck); e != nil {
			return e
		}
	}
	if in.flags&inlineFlag != 0 {
		if len(tags) > 0 || in.size > d.inodeSize {
			return f.ErrCorrupt
		}
		if int64(len(in.bytes)) == d.inodeSize {
			_, n, e := inline(in)
			if e != nil || in.size > n+60 {
				return f.ErrCorrupt
			}
		}
	} else if len(tags) == 0 && (in.size != p.latest.size || !bytes.Equal(in.bytes[40:100], p.latest.bytes[40:100])) {
		return f.ErrCorrupt
	}
	p.versions = append(p.versions, fastVersion{in: in, tags: tags})
	return nil
}

func (x *fastScan) earlierInline(ctx context.Context, p *fastFile, obj f.Object) (f.Object, error) {
	d, in := x.s.d, p.latest
	if p.updates == 0 || int64(len(in.bytes)) == d.inodeSize {
		runs, e := d.mapping(ctx, in)
		if e != nil {
			return f.Object{}, e
		}
		obj.Runs = runs
		source := "last committed ordinary inode before fast unlink"
		if p.updates != 0 {
			source = "complete sealed inode update with slot checksum"
		}
		obj.Evidence = append(obj.Evidence, f.Finding{Check: "inline source", Result: "sealed", Reason: source})
		return obj, nil
	}
	if in.size > 0 {
		obj.Runs = []f.Run{{Span: f.Span{Length: min(in.size, 60)}, Member: d.member.ID, State: f.Data, Physical: in.loc + 40, Reason: "fast-commit inline prefix"}}
	}
	if in.size > 60 {
		obj.Runs = append(obj.Runs, f.Run{Span: f.Span{Offset: 60, Length: in.size - 60}, State: f.Missing, Reason: "inline attribute not present in short inode record"})
	}
	obj.Evidence = append(obj.Evidence, f.Finding{Check: "inline source", Result: "prefix", Reason: "prior suffix corroborated slot checksum, only bytes physically present in the last fast update are mapped"})
	return obj, nil
}

// Check the earlier file against the ordinary tree, including allocated
// directories, external indexes and all other named files. A sibling with
// an invalid checksum is already isolated and explicitly reported.
func (x *fastScan) checkEarlier(ctx context.Context) error {
	files := map[uint32]orphanSource{}
	for _, p := range x.completed {
		n := p.base.num
		if n != 0 && x.blocked[n] == "" && p.base.flags&extentFlag != 0 {
			files[n] = orphanSource{}
		}
	}
	if len(files) == 0 {
		return nil
	}
	if e := x.s.checkReservations(ctx, files, x.damaged); e != nil {
		if !isolated(e) {
			return e
		}
		for n := range files {
			x.blocked[n] = "unavailable earlier reservations"
		}
		return nil
	}
	for n, v := range files {
		if v.conflict != "" {
			x.blocked[n] = "overlapping earlier reservations"
		}
	}
	return nil
}
