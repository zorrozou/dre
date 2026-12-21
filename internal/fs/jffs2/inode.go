package jffs2

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	h "github.com/zorrozou/dre/pkg/history"
)

const (
	regular = 0x8000
	folder  = 0x4000
)

type file struct {
	mode    uint32
	owner   f.Key
	events  []h.Update
	invalid bool
}

func id(n uint32) string { return strconv.FormatUint(uint64(n), 10) }
func (d *disk) addInode(ctx context.Context, at, n int64, b []byte) error {
	ino, rev, mode := d.u32(b, 12), d.u32(b, 16), d.u32(b, 20)&0xf000
	if checksum(b[:60]) != d.u32(b, 64) || ino == 0 || rev == 0 || mode == 0 || ino == 1 && mode != folder {
		return f.ErrCorrupt
	}
	if d.files[ino] == nil {
		d.files[ino] = &file{mode: mode, owner: f.Key{Volume: d.id, Object: id(ino)}}
	}
	file := d.files[ino]
	if file.mode != mode {
		file.invalid = true
	}
	size, off := int64(d.u32(b, 28)), int64(d.u32(b, 44))
	stored, length := int64(d.u32(b, 48)), int64(d.u32(b, 52))
	if stored != n-68 {
		return f.ErrCorrupt
	}
	if mode != regular {
		return nil
	}
	if file.invalid || length > f.MaxUnitBytes || off > size || length > size-off || d.order.Uint16(b[58:]) != 0 {
		file.invalid = true
		return nil
	}
	ev := h.Update{Owner: file.owner, Size: size, Source: strconv.FormatInt(at, 10), At: h.Stamp{Timeline: file.owner.Object, Order: uint64(rev)}}
	if length == 0 {
		if stored != 0 || b[56] != 0 || d.u32(b, 60) != 0 {
			file.invalid = true
		}
	} else {
		r := f.Run{Span: f.Span{Offset: off, Length: length}}
		why := fmt.Sprintf("JFFS2 inode byte %d version %d", at, rev)
		r.Reason = why
		good := d.u32(b, 60) == 0
		if stored != 0 {
			data, ok, e := f.Exact(ctx, d.m.View, at+68, stored)
			if e != nil {
				return e
			}
			good = ok && checksum(data) == d.u32(b, 60)
		}
		switch {
		case !good:
			r.State = f.Missing
			r.Reason += ", unavailable or failed stored CRC"
		case b[56] == 0 && stored == length:
			r.State = f.Data
			r.Member = d.m.ID
			r.Physical = at + 68
		case b[56] == 1 && stored == 0:
			r.State = f.Zero
			r.Reason += ", explicit zero node"
		case (b[56] == 6 || b[56] == 7 || b[56] == 2 && length <= 65536) && stored > 0:
			codec := "zlib"
			switch b[56] {
			case 2:
				codec = "rtime"
			case 7:
				codec = "lzo1x"
			}
			r.State = f.Decoded
			r.Unit = &f.Unit{Codec: codec, Inputs: []f.EncodedRange{{Member: d.m.ID, Physical: at + 68, Length: stored}}, DecodedSize: length}
		default:
			r.State = f.Missing
			r.Reason += ", unsupported or inconsistent encoding"
		}
		ev.Writes = []f.Run{r}
	}
	file.events = append(file.events, ev)
	return nil
}

func (a *file) object(ctx context.Context, links []f.Link, status string) (f.Object, error) {
	if a.invalid || a.mode != regular || len(a.events) == 0 {
		return f.Object{}, f.ErrCorrupt
	}
	slices.SortFunc(a.events, func(x, y h.Update) int { return cmp.Compare(x.At.Order, y.At.Order) })
	for i := 1; i < len(a.events); i++ {
		// A missing version might have truncated the file. Versions can
		// disappear during garbage collection. Prefer a labelled gap.
		if a.events[i].At.Order > a.events[i-1].At.Order+1 {
			a.events[i].Reset = true
		}
	}
	last := a.events[len(a.events)-1]
	w := h.Window{Timeline: last.At.Timeline, Start: 1, End: last.At.Order}
	im, e := h.ResolveRanges(ctx, w, last.At, a.owner, a.events)
	if e != nil {
		return f.Object{}, e
	}
	key := a.owner
	key.Generation = strconv.FormatUint(last.At.Order, 10)
	o := f.Object{Key: key, Size: im.Size, Runs: im.Runs(), Links: links, Status: status}
	o.Evidence = []f.Finding{{Check: "JFFS2 file", Result: "mapped", Reason: fmt.Sprintf("latest inode byte %s, version %d, %d revisions, checked node CRC, data gaps mask older writes", im.Source, last.At.Order, len(a.events))}}
	if status == f.Deleted {
		o.Evidence = append(o.Evidence, f.Finding{Check: "JFFS2 unlink", Result: "observed", Reason: "terminal zero-target entry followed the prior name, no current link, inode time cannot be ordered against parent time"})
	}
	return o, nil
}
