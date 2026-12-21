package xfs

import (
	"bytes"
	"context"
	"fmt"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

const logRole = "xfs-log"
const rtRole = "xfs-rt"

var _ f.MultiDevice = Driver{}

func (Driver) AcceptAllocation(slot f.Slot) bool {
	return !slot.Missing && slot.Role != logRole
}

func (Driver) ValidateMembers(slots []f.Slot) error {
	if len(slots) < 1 || len(slots) > 3 {
		return f.ErrRange
	}
	var data, log, rt bool
	seen := map[string]bool{}
	for _, m := range slots {
		if m.ID == "" || m.Size <= 0 || seen[m.ID] {
			return f.ErrRange
		}
		seen[m.ID] = true
		switch {
		case m.ID == "data" && m.Role == "data" && !m.Missing && !data:
			data = true
		case m.ID != "data" && m.Role == logRole && !log:
			log = true
		case m.ID != "data" && m.Role == rtRole && !rt:
			rt = true
		default:
			return f.ErrRange
		}
	}
	if !data {
		return f.ErrRange
	}
	return nil
}

func primary(v f.Volume) (f.Member, error) {
	members := v.Members()
	if len(members) == 1 && members[0].Role != logRole && members[0].Role != rtRole {
		return v.Single()
	}
	slots := make([]f.Slot, 0, len(members))
	for _, m := range members {
		slots = append(slots, f.Slot{ID: m.ID, Role: m.Role, Size: m.Size, Missing: m.View == nil})
	}
	if e := (Driver{}).ValidateMembers(slots); e != nil {
		return f.Member{}, e
	}
	m, _ := v.Member("data")
	return m, nil
}

func externalMember(v f.Volume) (f.Member, bool) {
	for _, m := range v.Members() {
		if m.Role == logRole {
			return m, true
		}
	}
	return f.Member{}, false
}

func (g geometry) overlapsLog(block, n int64) bool {
	return !g.external && block < g.logstart+g.logblocks && block+n > g.logstart
}

// Log record positions (including h_prev_block) have their own sector
// origin. Never translate them into AG addresses on an external log.
func (d *disk) logReader() (func(context.Context, int64, int64) ([]byte, error), error) {
	if !d.external {
		return d.read, nil
	}
	m, ok := externalMember(d.vol)
	if !ok || m.View == nil {
		return nil, fmt.Errorf("%w: external XFS log member unavailable", f.ErrGap)
	}
	if m.Size < d.logblocks*d.block {
		return nil, fmt.Errorf("%w: truncated external XFS log member %s", f.ErrGap, m.ID)
	}
	return func(ctx context.Context, off, n int64) ([]byte, error) {
		if !(f.Span{Length: d.logblocks * d.block}).Contains(f.Span{Offset: off, Length: n}) {
			return nil, f.ErrRange
		}
		b, ok, e := f.Exact(ctx, m.View, off, n)
		if e != nil {
			return nil, e
		}
		if !ok {
			return nil, fmt.Errorf("%w: external XFS log member %s has an unreadable span", f.ErrGap, m.ID)
		}
		return b, nil
	}, nil
}

// A stopped volume may still have allocated inodes on disk whose retirement
// is already committed in a later active transaction. Require an exact
// match between the preimage in the log and the allocated checkpoint.
// No replay or modification of either member is necessary.
func pendingRetirement(in inode, versions []inode, tail uint64) bool {
	if tail == 0 || len(versions) < 2 || in.lsn == 0 || in.mode != regular || in.format != extents || in.links == 0 || in.birth == 0 ||
		versions[0].lsn < tail || versions[0].lsn <= in.lsn {
		return false
	}
	old, ok := previous(versions[0], versions)
	if !ok || old.number != in.number || old.birth != in.birth || old.gen != in.gen ||
		old.realtime != in.realtime || old.links != in.links || old.size != in.size || old.count != in.count || old.lsn != in.lsn ||
		in.count > uint64(min(len(in.body), len(old.body))/16) {
		return false
	}
	n := in.count * 16
	return bytes.Equal(in.body[:n], old.body[:n])
}
