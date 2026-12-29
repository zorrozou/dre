package job

import (
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/policy"
	"strings"
)

func inodeCheckOK(s string) bool { return s == "passed" || s == "not_stored" }

// Validate returned metadata without following driver-provided offsets.
// An incomplete record may not carry raw fields or grant delivery.
func ValidInodeReport(r *c.InodeReport, w c.Span, q c.Request) bool {
	if r == nil || !q.InodeInspection() || !w.Valid() || len(q.InspectInodes) > c.MaxInodeRequests || r.Status != "completed" && r.Status != "partial" {
		return false
	}
	if !r.Probe.Matched || r.Probe.Unsupported != "" {
		return r.Status == "partial" && len(r.Observations) == 0 && r.Geometry == nil
	}
	g := r.Geometry
	if g == nil || !w.Contains(g.Superblock) || !inodeCheckOK(g.SuperCheck) || g.BlockSize < 1 || g.BlockSize != r.Probe.BlockSize || g.Blocks < 1 || g.Blocks > w.Length/g.BlockSize || g.Inodes < 1 || g.Groups < 1 || g.InodesPerGroup < 1 || (g.Inodes-1)/g.InodesPerGroup >= g.Groups || g.BlocksPerGroup < 1 || g.DescriptorSize < 1 || g.InodeSize < 1 || g.InodeSize > g.BlockSize || len(r.Observations) != len(q.InspectInodes) {
		return false
	}
	if g.FirstOrdinary < 1 || g.FirstOrdinary > g.Inodes || g.BlockSize%g.InodeSize != 0 || g.DescriptorSize > g.BlockSize || g.InodesPerGroup > w.Length/g.InodeSize || (g.InodesPerGroup-1)/8 >= g.BlockSize {
		return false
	}
	w.Length = g.Blocks * g.BlockSize
	if !w.Contains(g.Superblock) {
		return false
	}
	if g.ClassicPointers && (!q.InodeMap || len(q.InspectInodes) == 0 || g.TableCheck != "checked" || g.CreatorOS == nil || *g.CreatorOS != 0 || g.InodeSize < 128 || g.BlockSize < 1024 || g.BlockSize > 65536 || g.BlockSize&(g.BlockSize-1) != 0) {
		return false
	}
	if len(q.InspectInodes) == 0 {
		return g.TableCheck == "not_requested" && r.Status == "completed"
	}
	if (g.CreatorOS != nil && *g.CreatorOS != 0) != (g.TableCheck == "unsupported_creator") {
		return false
	}
	switch g.TableCheck {
	case "unsupported_creator", "checked", "unavailable", "overlap", "invalid_descriptor":
	default:
		return false
	}
	partial := g.TableCheck != "checked"
	v := inodeLocations{g: g, member: w, areas: map[inodeArea]c.Span{{"super", -1}: g.Superblock}}
	for i, o := range r.Observations {
		if i > 0 && o.Number <= q.InspectInodes[i-1] || o.Number != q.InspectInodes[i] || !v.accepts(o, q.IncludeLive) {
			return false
		}
		if o.Fields != nil {
			if q.InodeMap != (o.Fields.Map != nil) {
				return false
			}
			if m := o.Fields.Map; m != nil {
				if !validInodeMap(m, &o, g) {
					return false
				}
				if m.Partial() {
					partial = true
				}
			}
			if q.InodeDetails != (o.Fields.Details != nil) {
				return false
			}
			if x := o.Fields.Details; x != nil {
				if !validInodeDetails(o, g) {
					return false
				}
				if x.State != "decoded" {
					partial = true
				}
			}
		}
		switch o.State {
		case "observed", "unused", "uninitialized", "live_not_requested", "reserved":
		default:
			partial = true
		}
	}
	return partial == (r.Status == "partial")
}

// The version-one format describes grouped, fixed-stride records.
// It does not assume that a group owns physically adjacent map and table blocks.
type inodeLocations struct {
	g      *c.InodeGeometry
	member c.Span
	// Each area has one role across all observations in the report.
	areas map[inodeArea]c.Span
}
type inodeArea struct {
	kind  string
	group int64
}

func (v *inodeLocations) area(kind string, group int64, a c.Span) bool {
	if !v.member.Contains(a) {
		return false
	}
	role := inodeArea{kind, group}
	if seen, ok := v.areas[role]; ok {
		return seen == a
	}
	for _, s := range v.areas {
		if s.Offset < a.End() && a.Offset < s.End() {
			return false
		}
	}
	v.areas[role] = a
	return true
}

func (v *inodeLocations) accepts(o c.InodeObservation, live bool) bool {
	g := v.g
	if o.Number == 0 || o.State != "observed" && o.Fields != nil {
		return false
	}
	if (o.Descriptor == nil) != (o.Group == nil) || (o.BitmapByte == nil) != (o.Bit == nil) {
		return false
	}
	if o.Descriptor == nil && o.DescriptorCheck != "" || o.BitmapByte == nil && (o.BitmapCheck != "" || o.Allocation != "") || o.Record == nil && o.RecordCheck != "" {
		return false
	}
	if o.Group == nil {
		if o.BitmapByte != nil || o.Record != nil {
			return false
		}
		if o.Number > uint64(g.Inodes) {
			return o.State == "out_of_range"
		}
		if g.TableCheck == "unavailable" || g.TableCheck == "unsupported_creator" {
			return o.State == "table_unavailable"
		}
		return o.State == "reserved"
	}
	if o.Number > uint64(g.Inodes) || o.Number < uint64(g.FirstOrdinary) && o.Number != 2 || g.TableCheck == "unavailable" || g.TableCheck == "unsupported_creator" {
		return false
	}
	id := (int64(o.Number) - 1) / g.InodesPerGroup
	idx := (int64(o.Number) - 1) % g.InodesPerGroup
	if *o.Group != id || o.Descriptor.Length != g.DescriptorSize || !v.area("descriptor", id, *o.Descriptor) {
		return false
	}
	if o.BitmapByte == nil {
		if o.Record != nil {
			return false
		}
		if o.DescriptorCheck == "invalid" {
			return o.State == "invalid_descriptor" && g.TableCheck == "invalid_descriptor"
		}
		if !inodeCheckOK(o.DescriptorCheck) {
			return false
		}
		if g.TableCheck != "checked" {
			return o.State == "unsafe_layout"
		}
		return o.State == "uninitialized"
	}
	if !inodeCheckOK(o.DescriptorCheck) || g.TableCheck != "checked" || o.BitmapByte.Length != 1 || *o.Bit != uint8(idx%8) || !v.member.Contains(*o.BitmapByte) {
		return false
	}
	bm := c.Span{Offset: o.BitmapByte.Offset - idx/8, Length: g.BlockSize}
	if bm.Offset%g.BlockSize != 0 || !v.area("bitmap", id, bm) {
		return false
	}
	if o.Allocation == "" {
		return o.Record == nil && o.State == "unknown_allocation" && (o.BitmapCheck == "invalid" || o.BitmapCheck == "unavailable")
	}
	if !inodeCheckOK(o.BitmapCheck) || o.Allocation != "allocated" && o.Allocation != "free" {
		return false
	}
	used := o.Allocation == "allocated"
	if used && !live {
		return o.State == "live_not_requested" && o.Record == nil
	}
	if o.Record == nil || o.Record.Length != g.InodeSize || !v.member.Contains(*o.Record) {
		return false
	}
	table := c.Span{Offset: o.Record.Offset - idx*g.InodeSize, Length: g.InodesPerGroup * g.InodeSize}
	if table.Offset%g.BlockSize != 0 || !v.area("table", id, table) {
		return false
	}
	switch o.State {
	case "unused":
		return !used && o.RecordCheck == "empty"
	case "unreadable_record":
		return o.RecordCheck == "unavailable"
	case "invalid_record":
		return o.RecordCheck == "invalid"
	case "unsupported_record", "inconsistent_record":
		return inodeCheckOK(o.RecordCheck)
	case "observed":
		f := o.Fields
		if f == nil || !inodeCheckOK(o.RecordCheck) || f.Size < 0 || f.Kind != "file" && f.Kind != "directory" {
			return false
		}
		if f.Kind == "file" && f.Mode&0xf000 != 0x8000 || f.Kind == "directory" && f.Mode&0xf000 != 0x4000 {
			return false
		}
		if used {
			return f.Links > 0 && f.DTimeRaw == 0
		}
		return f.Links == 0 && f.DTimeRaw != 0
	default:
		return false
	}
}

func (st *State) validInodes() bool {
	p, r := st.Plan, &st.Report
	q := p.Request
	if !q.InodeInspection() {
		return r.Inodes == nil
	}
	if q.InodeMap != strings.Contains(p.Algorithm, "+inode-map/1") || q.InodeDetails != strings.Contains(p.Algorithm, "+inode-details/1") || !strings.Contains(p.Algorithm, "+inode-inspection/1") || !policy.BoundPlan(p, c.Grant{PlanID: p.ID}) || len(p.Filesystems) != 1 ||
		st.Phase != "scan" && st.Phase != "done" || st.Batch != nil || st.Staging != nil || st.Pending != nil || st.Cleanup != "" || len(r.Candidates) != 0 || len(r.Receipts) != 0 || len(r.Trimmed) != 0 || len(r.Filesystems) != 0 || len(r.Volumes) != 0 || len(r.BackupLayouts) != 0 || len(r.BlockSizes) != 0 || r.Coverage != nil || r.Directories != nil || r.Allocation != nil || r.MD != nil || r.LVM != nil || r.RawFragments != nil || r.Summary.Written != 0 || r.Summary.Delivered != 0 || r.Summary.Candidates != 0 {
		return false
	}
	if st.Phase == "done" {
		want := "completed"
		if r.Inodes == nil || r.Inodes.Status != "completed" || r.Layout != nil && r.Layout.Status != "consistent" {
			want = "partial"
		}
		if r.Summary.Status != want {
			return false
		}
	}
	w := q.Read
	if (r.Layout != nil) != (q.Partition != 0) {
		return false
	}
	if l := r.Layout; l != nil {
		if l.Selected == nil {
			return r.Inodes == nil
		}
		if l.Selected.Number != q.Partition || l.Selected.Available == nil || !w.Contains(*l.Selected.Available) {
			return false
		}
		w = *l.Selected.Available
	}
	w.Offset = 0
	return r.Inodes != nil && r.Inodes.Driver == p.Filesystems[0] && ValidInodeReport(r.Inodes, w, q)
}
