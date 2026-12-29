package job

import (
	"encoding/json"
	"fmt"
	"strings"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/layout/lvm2"
	"github.com/zorrozou/dre/internal/layout/md"
	"github.com/zorrozou/dre/internal/policy"
)

// Keep partition-qualified inspections distinct from plain inventories,
// direct recovery and multi-layer assembly reports.
func (st *State) validMemberPartitions() bool {
	p, r := &st.Plan, &st.Report
	q := p.Request
	if !q.MemberPartitions {
		return (r.MD == nil || len(r.MD.Disks) == 0) && (r.LVM == nil || len(r.LVM.Disks) == 0)
	}
	if q.InspectMD == q.InspectLVM || q.InspectMD != (r.MD != nil) || q.InspectLVM != (r.LVM != nil) || !strings.Contains(p.Algorithm, "+member-partitions/1+partitions/1") || !policy.BoundPlan(*p, c.Grant{PlanID: p.ID}) {
		return false
	}
	if st.Phase != "scan" && st.Phase != "done" || st.Pending != nil || st.Staging != nil || st.Cleanup != "" || st.Batch != nil ||
		r.Layout != nil || r.Inodes != nil || r.Directories != nil || r.Allocation != nil || r.RawFragments != nil ||
		len(r.Candidates) != 0 || len(r.Receipts) != 0 || len(r.Filesystems) != 0 || len(r.Volumes) != 0 ||
		r.Summary.Candidates != 0 || r.Summary.Delivered != 0 || r.Summary.Written != 0 || r.Summary.Scanned != 0 {
		return false
	}
	var inventory any
	var status string
	var arrays, versions int
	if q.InspectMD {
		sizes := childSizes(p, r.MD.Disks)
		if sizes == nil || !md.ValidPartitionReport(r.MD, sizes) {
			return false
		}
		inventory, status, arrays = r.MD, r.MD.Status, len(r.MD.Arrays)
	} else {
		sizes := childSizes(p, r.LVM.Disks)
		if sizes == nil || !lvm2.ValidPartitionReport(r.LVM, sizes, c.LVMInspectOptions{History: q.LVMHistory, Backup: q.LVMBackup}) {
			return false
		}
		inventory, status, versions = r.LVM, r.LVM.Status, len(r.LVM.Groups)
	}
	b, err := json.Marshal(inventory)
	if err != nil || checksum(b) != st.Digest {
		return false
	}
	if st.Phase == "done" {
		want := "partial"
		if status == "consistent" {
			want = "completed"
		}
		if r.Summary.Status != want || r.Summary.MDArrays != arrays || r.Summary.LVMVersions != versions {
			return false
		}
	}
	return true
}

// childSizes verifies that every derived view is complete, bounded,
// sector-aligned and uniquely attached. It never opens a named source.
func childSizes(p *c.PlanSpec, disks []c.MemberDisk) map[string]int64 {
	q := p.Request
	if len(disks) < 1 || len(disks) > 256 {
		return nil
	}
	parents := map[string]int64{}
	if g := q.Storage; g == nil {
		parents[p.Origin.ID] = q.Read.Length
	} else {
		bounds := map[string]int64{}
		for _, d := range p.Views {
			bounds[d.ID] = d.Read.Length
		}
		parents[g.Target] = q.Read.Length
		for _, b := range g.Attachments {
			parents[b.View] = bounds[b.View]
		}
	}
	sizes := map[string]int64{}
	if q.LVMBackup != "" {
		if !q.InspectLVM || parents[q.LVMBackup] <= 0 {
			return nil
		}
		sizes[q.LVMBackup] = parents[q.LVMBackup]
		delete(parents, q.LVMBackup)
	}
	if len(parents) != len(disks) {
		return nil
	}
	count := len(sizes)
	for i, d := range disks {
		if i > 0 && disks[i-1].ID >= d.ID || d.Size <= 0 || d.Size != parents[d.ID] || !ValidID(d.Digest) {
			return nil
		}
		switch d.Status {
		case "unknown", "conflict":
			if d.Scheme != "" || d.Sector != 0 || len(d.Partitions) != 0 || len(d.Issues) == 0 {
				return nil
			}
			continue
		case "consistent", "degraded":
			if (d.Status == "consistent") != (len(d.Issues) == 0) {
				return nil
			}
		default:
			return nil
		}
		if d.Sector != 512 && d.Sector != 4096 || q.SectorSize != 0 && d.Sector != q.SectorSize ||
			d.Scheme != "mbr" && d.Scheme != "gpt" || d.Scheme == "mbr" && q.SectorSize == 0 && d.Sector != 512 {
			return nil
		}
		count += len(d.Partitions)
		if count > 256 {
			return nil
		}
		w := c.Span{Length: d.Size}
		for j, part := range d.Partitions {
			s := part.Span
			if part.Number < 1 || part.Number > 16384 || j > 0 && part.Number <= d.Partitions[j-1].Number ||
				!s.Valid() || s.Offset == 0 || s.Offset%d.Sector != 0 || s.Length%d.Sector != 0 || part.PossibleClone && d.Scheme != "gpt" {
				return nil
			}
			for _, before := range d.Partitions[:j] {
				if s.Offset < before.Span.End() && before.Span.Offset < s.End() {
					return nil
				}
			}
			if !w.Contains(s) {
				if part.Input != "" || d.Status != "degraded" {
					return nil
				}
				continue
			}
			if part.Input == q.LVMBackup || part.Input != fmt.Sprintf("d%03dp%05d", i, part.Number) {
				return nil
			}
			sizes[part.Input] = s.Length
		}
	}
	return sizes
}
