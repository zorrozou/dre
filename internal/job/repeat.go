package job

import (
	"math"
	"slices"

	c "github.com/zorrozou/dre/internal/contracts"
	"strings"
)

func (st *State) validRepeats() bool {
	q := st.Plan.Request
	if q.ScanAllocated != strings.Contains(st.Plan.Algorithm, "+allocated-leaves/1") || q.ScanAllocated && !slices.Contains(q.Methods, "ext4.aggressive") {
		return false
	}
	if q.NoDedup != strings.Contains(st.Plan.Algorithm, "+keep-leaves/1") || q.NoDedup && !slices.Contains(q.Methods, "ext4.aggressive") {
		return false
	}
	var count int
	var bytes int64
	for _, x := range st.Report.Candidates {
		if x.File == nil || x.File.RepeatedBytes == 0 {
			continue
		}
		o := x.File
		if !q.NoDedup || x.Driver != "ext4" || o.Fragment == nil || o.RepeatedBytes < 0 || o.RepeatedBytes > o.Size || o.RepeatedBytes > math.MaxInt64-bytes {
			return false
		}
		var mapped int64
		for _, r := range o.Runs {
			if r.State == c.Data {
				if !r.Valid() || r.Length > o.Size-mapped {
					return false
				}
				mapped += r.Length
			}
		}
		if o.RepeatedBytes > mapped {
			return false
		}
		count++
		bytes += o.RepeatedBytes
	}
	found := false
	for _, p := range st.Report.Filesystems {
		if p.RepeatedFragments < 0 || p.RepeatedBytes < 0 || p.RepeatedFragments > p.Objects || (p.RepeatedFragments > 0) != (p.RepeatedBytes > 0) ||
			p.RepeatedFragments > 0 && (!q.NoDedup || p.Driver.Name != "ext4") {
			return false
		}
		if p.Driver.Name == "ext4" {
			if found || p.RepeatedFragments < count || p.RepeatedBytes < bytes || p.Filtered == 0 && (p.RepeatedFragments != count || p.RepeatedBytes != bytes) {
				return false
			}
			found = true
		}
	}
	return count == 0 || found
}
