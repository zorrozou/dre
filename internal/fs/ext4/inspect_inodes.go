package ext4

import (
	"context"
	"errors"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"math"
)

var _ f.InodeInspector = Driver{}

func (d *disk) inspectionTables() bool {
	audit := *d
	audit.tablesBackup = &tableGeometry{slots: map[int64]bool{0: true}, reserved: d.placement.extra}
	for i := int64(1); i < d.groups; i++ {
		if d.placement.contains(i) {
			audit.tablesBackup.slots[i] = true
		}
	}
	return audit.tableRanges(d.groupsData)
}

func emptyInode(b []byte) bool {
	for _, v := range b {
		if v != 0 {
			return false
		}
	}
	return true
}

func inodeCheckStatus(checked bool) string {
	if checked {
		return "passed"
	}
	return "not_stored"
}

func (cfg Driver) InspectInodes(ctx context.Context, vol f.Volume, probe f.Probe, opts f.InodeOptions) (f.InodeReport, error) {
	r := f.InodeReport{Driver: cfg.Spec(), Probe: probe, Status: "completed"}
	if len(vol.Members()) != 1 || len(opts.Numbers) > f.MaxInodeRequests {
		return r, f.ErrRange
	}
	m, e := dataMember(vol)
	if e != nil {
		return r, e
	}
	g, p, e := geometryOf(ctx, m)
	if e != nil {
		return r, e
	}
	if !p.Matched || p.Unsupported != "" || p != probe {
		return r, f.ErrCorrupt
	}
	info := &f.InodeGeometry{CreatorOS: &g.creatorOS, Superblock: f.Span{Offset: 1024, Length: 1024}, SuperCheck: inodeCheckStatus(g.metadata),
		Blocks: g.blocks, BlockSize: g.block, Inodes: g.inodes, InodeSize: g.inodeSize, FirstOrdinary: g.firstInode,
		Groups: g.groups, BlocksPerGroup: g.bpg, InodesPerGroup: g.ipg, DescriptorSize: g.descSize, TableCheck: "not_requested"}
	r.Geometry = info
	if len(opts.Numbers) == 0 {
		return r, nil
	}
	var d *disk
	if g.creatorOS != 0 {
		info.TableCheck = "unsupported_creator"
	} else {
		d, e = openDisk(ctx, m, probe)
		if e != nil {
			if !isolated(e) {
				return r, e
			}
			info.TableCheck = "unavailable"
		} else {
			info.TableCheck = "checked"
			for _, grp := range d.groupsData {
				if grp.invalid {
					info.TableCheck = "invalid_descriptor"
					break
				}
			}
			if info.TableCheck == "checked" && !d.inspectionTables() {
				info.TableCheck = "overlap"
			}
		}
	}
	if info.TableCheck != "checked" {
		r.Status = "partial"
	} else if opts.Map && d != nil && !d.extentMaps && !d.inlineData {
		info.ClassicPointers = true
	}
	for i, no := range opts.Numbers {
		if e = ctx.Err(); e != nil {
			return r, e
		}
		if no == 0 || i > 0 && no <= opts.Numbers[i-1] {
			return r, f.ErrRange
		}
		row := f.InodeObservation{Number: no}
		switch {
		case no > uint64(g.inodes) || no > math.MaxUint32:
			row.State = "out_of_range"
		case d == nil:
			row.State = "table_unavailable"
		case d.systemInode(uint32(no)):
			row.State = "reserved"
		default:
			group := (int64(no) - 1) / g.ipg
			row.Group = &group
			row.Descriptor = &f.Span{Offset: (g.first+1)*g.block + group*g.descSize, Length: g.descSize}
			row.DescriptorCheck = inodeCheckStatus(g.metadata || g.legacyGDT)
			switch {
			case d.groupsData[group].invalid:
				row.DescriptorCheck = "invalid"
				row.State = "invalid_descriptor"
			case info.TableCheck != "checked":
				row.State = "unsafe_layout"
			default:
				if e = d.inspectOne(ctx, &row, opts, info); e != nil {
					return r, e
				}
			}
		}
		if row.Fields != nil && row.Fields.Map != nil && row.Fields.Map.Partial() {
			r.Status = "partial"
		}
		if row.Fields != nil && row.Fields.Details != nil && row.Fields.Details.State != "decoded" {
			r.Status = "partial"
		}
		if row.State != "observed" && row.State != "live_not_requested" && row.State != "unused" && row.State != "reserved" && row.State != "uninitialized" {
			r.Status = "partial"
		}
		r.Observations = append(r.Observations, row)
	}
	return r, nil
}

// The allocation decision precedes the record read. Never follow data,
// indirect block, symlink, journal, ACL or external attribute pointers.
func (d *disk) inspectOne(ctx context.Context, row *f.InodeObservation, opts f.InodeOptions, info *f.InodeGeometry) error {
	group := *row.Group
	g := d.groupsData[group]
	if g.flags&1 != 0 {
		row.State = "uninitialized"
		return nil
	}
	idx := (int64(row.Number) - 1) % d.ipg
	bit := uint8(idx % 8)
	row.Bit = &bit
	row.BitmapByte = &f.Span{Offset: g.inodeMap*d.block + idx/8, Length: 1}
	used, e := d.allocation(ctx, group, idx, true)
	if e != nil {
		if !isolated(e) {
			return e
		}
		row.BitmapCheck = "unavailable"
		if errors.Is(e, f.ErrCorrupt) {
			row.BitmapCheck = "invalid"
		}
		row.State = "unknown_allocation"
		return nil
	}
	row.BitmapCheck = inodeCheckStatus(d.metadata)
	row.Allocation = "free"
	if used {
		row.Allocation = "allocated"
		if !opts.IncludeLive {
			row.State = "live_not_requested"
			return nil
		}
	}
	at := g.table*d.block + idx*d.inodeSize
	row.Record = &f.Span{Offset: at, Length: d.inodeSize}
	b, e := d.read(ctx, at, d.inodeSize)
	if e != nil {
		if !isolated(e) {
			return e
		}
		row.RecordCheck = "unavailable"
		row.State = "unreadable_record"
		return nil
	}
	if !used && emptyInode(b) {
		row.RecordCheck = "empty"
		row.State = "unused"
		return nil
	}
	if !validInodeExtra(b) {
		row.RecordCheck = "invalid"
		row.State = "invalid_record"
		return nil
	}
	in := inodeHeader(int64(row.Number), at, b)
	if _, e = d.checkedInode(in); e != nil {
		if !isolated(e) {
			return e
		}
		row.RecordCheck = "invalid"
		row.State = "invalid_record"
		return nil
	}
	row.RecordCheck = inodeCheckStatus(d.metadata)
	if in.flags&(eaInodeFlag|encryptedFlag) != 0 || in.kind != modeFile && in.kind != modeDir {
		row.State = "unsupported_record"
		return nil
	}
	size := int64(u32(b, 4)) | int64(u32(b, 108))<<32
	if size < 0 || used && (in.links == 0 || in.dtime != 0) || !used && (in.links != 0 || in.dtime == 0) {
		row.State = "inconsistent_record"
		return nil
	}
	row.Fields = observedFields(in, size)
	if opts.Map {
		if info.CanInspectPointers(row.Fields) {
			m := observedPointers(b)
			if !m.ClassifyPointers(info, row) {
				return f.ErrCorrupt
			}
			row.Fields.Map = m
		} else {
			row.Fields.Map = d.inspectRoot(b, row.Fields.Flags)
		}
	}
	if opts.Details {
		row.Fields.Details = d.details(b, row.Fields)
	}
	row.State = "observed"
	return nil
}

// Share the bounded field decoder between verified table inspections
// and detached records. Keep provenance and allocation checks separate.
func validInodeExtra(b []byte) bool {
	if len(b) == 128 {
		return true
	}
	if len(b) < 132 {
		return false
	}
	n := int(u16(b, 128))
	return n <= len(b)-128 && n%4 == 0
}

func observedFields(in inode, size int64) *f.InodeFields {
	b := in.bytes
	kind := "file"
	if in.kind == modeDir {
		kind = "directory"
	}
	return &f.InodeFields{Kind: kind, Mode: u16(b, 0), Links: in.links, Size: size, Flags: in.flags, Generation: in.gen,
		ATimeLow: u32(b, 8), CTimeLow: u32(b, 12), MTimeLow: u32(b, 16), DTimeRaw: in.dtime, BlocksLow: u32(b, 28)}
}
func observedPointers(b []byte) *f.InodeMap {
	m := &f.InodeMap{Pointers: make([]f.InodePointer, 15)}
	for i := range m.Pointers {
		m.Pointers[i].Physical = u32(b, 40+4*i)
	}
	return m
}
