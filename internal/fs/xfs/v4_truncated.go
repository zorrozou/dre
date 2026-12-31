package xfs

import (
	"context"
	"crypto/sha256"
	"fmt"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// A V4 prefix cannot advertise a V5 allocation map. Missing physical
// bytes do not prove free space and cannot be used for carve exclusion.
func (d truncatedDriver) AcceptAllocation(s f.Slot) bool {
	return !d.v4 && d.Driver.AcceptAllocation(s)
}

// Keep the captured and declared ends separate. This digest covers the
// superblock sectors with both neighbors present, in physical order. It
// binds discovery to both surveys, including mutable counter bytes.
type v4Capture struct {
	length int64
	digest string
}

func (c v4Capture) accepts(row f.BackupLayout) bool {
	sec := int64(row.Fields["sector_size"])
	stride := row.BlockSize * int64(row.Fields["blocks_per_group"])
	if c.length >= row.Size || sec < 512 || stride < 3*sec || c.length < 3*sec || len(row.Copies) < 2 ||
		(c.length-3*sec)/stride != int64(len(row.Copies)) {
		return false
	}
	sum := sha256.New()
	if row.Primary != nil {
		fmt.Fprintf(sum, "0/%s;", row.Primary.PageSHA256)
	}
	for i, x := range row.Copies {
		if x.Slot != uint64(i+1) {
			return false
		}
		fmt.Fprintf(sum, "%d/%s;", x.Slot, x.PageSHA256)
	}
	return fmt.Sprintf("%x", sum.Sum(nil)) == c.digest
}

// A final full superblock cut off before its two neighbors is checked
// for conflicts, but is never a witness. A partial one has no authority.
func (c v4Capture) verify(ctx context.Context, m f.Member, row f.BackupLayout, result f.GeometryResult) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if len(result.Proofs) < len(row.Copies) || len(result.Proofs) > len(row.Copies)+1 ||
		result.Usable != len(result.Proofs) {
		return "", nil
	}
	extra := ""
	for i, p := range result.Proofs {
		if p.Copy.Slot != uint64(i+1) || p.Copy.End() > c.length || p.Verdict != f.ReplicaChecked {
			return "", nil
		}
		if i < len(row.Copies) {
			if row.Copies[i].PageSHA256 != p.PageSHA256 {
				return "", nil
			}
		} else {
			extra = ", last unpaired sector SHA256 " + p.PageSHA256
		}
	}
	if row.Primary != nil {
		b, ok, err := f.Exact(ctx, m.View, 0, int64(row.Fields["sector_size"]))
		if err != nil {
			return "", err
		}
		if !ok || fmt.Sprintf("%x", sha256.Sum256(b)) != row.Primary.PageSHA256 {
			return "", nil
		}
	}
	return ", captured V4 superblocks SHA256 " + c.digest + extra, nil
}
