package squashfs

import (
	"context"
	"fmt"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

const storedBit = 1 << 24

func (d *disk) blockRun(span f.Span, at int64, word uint32, tail bool, skip int64) (f.Run, int64, error) {
	r := f.Run{Span: span}
	stored := int64(word &^ storedBit)
	if !span.Valid() || span.Length > d.block || stored == 0 || stored > d.block || at < d.data || at > d.inodes-stored || skip < 0 || skip > d.block-span.Length {
		return r, 0, f.ErrCorrupt
	}
	if word&storedBit != 0 {
		if skip+span.Length > stored || !tail && span.Length != stored {
			return r, 0, f.ErrCorrupt
		}
		r.Member = d.m.ID
		r.Physical = at + skip
		r.State = f.Data
		if tail {
			r.Reason = "stored fragment slice"
		}
	} else {
		end := span.Length
		if tail {
			end = d.block
			r.Reason = "shared compressed fragment slice"
		}
		r.State = f.Decoded
		r.Unit = &f.Unit{Codec: d.codec, MaxWindow: d.window(), DecodedSize: end, Inputs: []f.EncodedRange{{Member: d.m.ID, Physical: at, Length: stored}}, Skip: skip, MinDecoded: skip + span.Length}
	}
	return r, stored, nil
}

func (d *disk) object(ctx context.Context, item *file) (f.Object, error) {
	proof := fmt.Sprintf("inode page at %d, offset %d, links %d of %d", d.inodes+int64(item.ref>>16), uint16(item.ref), len(item.paths), item.links)
	if d.export != -1 {
		proof += ", export lookup agrees"
	}
	o := f.Object{Key: f.Key{Volume: d.id, Object: number(item.id)}, Size: item.length, Status: f.Live, Links: item.paths, Evidence: []f.Finding{{Check: "squashfs inode", Result: "mapped", Reason: proof}}}
	if o.Size == 0 {
		return o, nil
	}
	n := (o.Size-1)/d.block + 1
	if n > 32768 {
		return o, f.ErrBudget
	}
	tail := item.fragment != noFrag
	if tail {
		n--
	}
	c := item.blocks
	list, e := c.take(ctx, n*4)
	if e != nil {
		return o, e
	}
	at := item.position
	for i := int64(0); i < n; i++ {
		if e := ctx.Err(); e != nil {
			return o, e
		}
		word := u32(list, int(4*i))
		span := f.Span{Offset: i * d.block, Length: min(d.block, o.Size-i*d.block)}
		if word == 0 {
			o.Runs = append(o.Runs, f.Run{Span: span, State: f.Zero, Reason: "explicit sparse block in inode block list"})
			continue
		}
		r, stored, e := d.blockRun(span, at, word, false, 0)
		if e != nil {
			return o, e
		}
		o.Runs = append(o.Runs, r)
		at += stored
	}
	if tail {
		span := f.Span{Offset: n * d.block, Length: o.Size - n*d.block}
		b, e := d.record(ctx, &d.fragTable, item.fragment, 16)
		var r f.Run
		if e == nil {
			r, _, e = d.blockRun(span, i64(b, 0), u32(b, 8), true, item.offset)
		}
		if e != nil {
			if !damaged(e) {
				return o, e
			}
			r = f.Run{Span: span, State: f.Missing, Reason: "unverified SquashFS fragment record"}
		}
		o.Runs = append(o.Runs, r)
		o.Evidence = append(o.Evidence, f.Finding{Check: "squashfs fragment", Result: string(r.State), Reason: fmt.Sprintf("fragment %d, offset %d, length %d", item.fragment, item.offset, span.Length)})
	}
	return o, nil
}

func (s *scanner) Next(ctx context.Context, cursor uint64, limit int) (f.Batch, error) {
	var batch f.Batch
	if limit < 1 || cursor > uint64(len(s.files)) {
		return batch, f.ErrRange
	}
	if err := ctx.Err(); err != nil {
		return batch, err
	}
	if cursor == 0 {
		batch.Issues = s.issues
	}
	next := int(cursor)
	runs := 0
	for next < len(s.files) && next-int(cursor) < min(64, limit) && runs < 4096 {
		item := s.files[next]
		next++
		o, e := s.object(ctx, item)
		if e != nil {
			if !damaged(e) {
				return f.Batch{}, e
			}
			batch.Issues = append(batch.Issues, f.Finding{Check: "squashfs file", Result: "unavailable", Reason: "invalid block list at inode " + number(item.id)})
			continue
		}
		batch.Objects = append(batch.Objects, o)
		runs += len(o.Runs)
	}
	batch.Next = uint64(next)
	batch.Done = next == len(s.files)
	return batch, nil
}
