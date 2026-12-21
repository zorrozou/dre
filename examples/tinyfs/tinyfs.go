// Package tinyfs teaches the filesystem driver contract with an invented
// image format. It is never registered in the production CLI.
package tinyfs

import (
	"context"
	"encoding/binary"
	"io/fs"
	"strconv"
	"strings"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type Driver struct{}

var _ f.Driver = Driver{}

const (
	header = 16
	record = 96
)

// Format: "TFS1", little-endian record count and 64-bit volume ID.
// Rows contain status, name length, two reserved bytes, object, generation,
// snapshot, offset, size and up to 72 bytes of canonical relative path.
func (Driver) Spec() f.Spec { return f.Spec{Name: "tinyfs", Version: "1"} }
func (Driver) Probe(ctx context.Context, v f.Volume) (f.Probe, error) {
	m, e := v.Single()
	if e != nil {
		return f.Probe{}, e
	}
	b, ok, e := f.Exact(ctx, m.View, 0, header)
	if e != nil {
		return f.Probe{}, e
	}
	if !ok || string(b[:4]) != "TFS1" {
		return f.Probe{Reason: "no complete TFS1 header"}, nil
	}
	id := strconv.FormatUint(binary.LittleEndian.Uint64(b[8:]), 16)
	n := int64(binary.LittleEndian.Uint32(b[4:]))
	if n > 65536 || header+n*record > m.Size {
		return f.Probe{}, f.ErrCorrupt
	}
	return f.Probe{Matched: true, VolumeID: id, Reason: "TFS1 with bounded table"}, nil
}
func (Driver) Open(ctx context.Context, v f.Volume, p f.Probe) (f.Scanner, error) {
	m, e := v.Single()
	if e != nil {
		return nil, e
	}
	b, ok, e := f.Exact(ctx, m.View, 4, 4)
	if e != nil {
		return nil, e
	}
	if !ok || !p.Matched {
		return nil, f.ErrCorrupt
	}
	count := uint64(binary.LittleEndian.Uint32(b))
	if count > 65536 || header+int64(count)*record > m.Size {
		return nil, f.ErrCorrupt
	}
	return f.ScanFunc(func(ctx context.Context, cursor uint64, limit int) (f.Batch, error) {
		var out f.Batch
		if err := ctx.Err(); err != nil {
			return out, err
		}
		if cursor > count || limit < 1 {
			return out, f.ErrRange
		}
		// Return at most two rows to make resume and empty batches easy to test.
		end := min(count, cursor+uint64(min(limit, 2)))
		for i := cursor; i < end; i++ {
			pos := header + int64(i)*record
			row, ok, e := f.Exact(ctx, m.View, pos, record)
			if e != nil {
				return out, e
			}
			if !ok {
				out.Issues = append(out.Issues, f.Finding{Check: "record", Result: "unknown", Reason: "missing row " + strconv.FormatUint(i, 10)})
				continue
			}
			obj, e := decode(row, p.VolumeID, m, header+int64(count)*record)
			if e != nil {
				return out, e
			}
			out.Objects = append(out.Objects, obj)
		}
		out.Next = end
		out.Done = end == count
		return out, nil
	}), nil
}
func decode(b []byte, volume string, m f.Member, tableEnd int64) (f.Object, error) {
	u32 := func(pos int) uint32 { return binary.LittleEndian.Uint32(b[pos:]) }
	text := func(pos int) string { return strconv.FormatUint(uint64(u32(pos)), 10) }
	obj := f.Object{Key: f.Key{Volume: volume, Object: text(4), Generation: text(8)}, Size: int64(u32(20))}
	switch b[0] {
	case 1:
		obj.Status = f.Deleted
	case 2:
		obj.Status = f.Live
	case 3:
		obj.Status = f.Historical
	default:
		return obj, f.ErrCorrupt
	}
	if u32(12) != 0 {
		obj.Key.Snapshot = text(12)
	}
	n := int(b[1])
	if n > len(b)-24 {
		return obj, f.ErrCorrupt
	}
	if n > 0 {
		name := string(b[24 : 24+n])
		if !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\:\x00") {
			return obj, f.ErrCorrupt
		}
		visibility := f.Visible
		if obj.Status == f.Deleted {
			visibility = f.Deleted
		}
		// This invented format stores the entire authoritative name in a row.
		// Real filesystems must validate the full parent chain and generation.
		obj.Links = []f.Link{{Path: name, Visibility: visibility, Proven: true, Reason: "absolute-in-volume record name"}}
	}
	if obj.Size > 0 {
		off := int64(u32(16))
		if off < tableEnd || obj.Size > m.Size-off {
			return obj, f.ErrRange
		}
		obj.Runs = []f.Run{{Span: f.Span{Length: obj.Size}, Member: m.ID, Physical: off, State: f.Data}}
	}
	obj.Evidence = []f.Finding{{Check: "TFS1 row", Result: "passed", Reason: "record and data range in bounds"}}
	return obj, nil
}
