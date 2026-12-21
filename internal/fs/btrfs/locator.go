package btrfs

import (
	"context"
	"errors"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// A volume search finds one device, never the aggregate logical space.
// The header address is relative to that member. Backup superblocks share
// this magic but cannot establish a new member start on their own.
func (Driver) Anchor() ([]byte, int64) { return []byte(magic), mainSuper + 64 }

func (Driver) Locate(ctx context.Context, v f.Volume) (int64, error) {
	if e := ctx.Err(); e != nil {
		return 0, e
	}
	m, e := v.Single()
	if e != nil || m.Size < mainSuper+superBytes {
		return 0, e
	}
	b, ok, e := f.Exact(ctx, m.View, mainSuper, superBytes)
	if e != nil || !ok {
		return 0, e
	}
	primary, e := parseSuper(b, mainSuper, m.Size)
	if e != nil {
		return 0, nil
	}
	n := primary.dev.size
	if primary.total < n || primary.devices == 1 && primary.total != n || primary.devices > 1 && primary.total == n {
		return 0, nil
	}

	// Do not allow unrelated data after the candidate to supply or veto a
	// mirror. A change of width or a newer backup needs an explicit view.
	m.View, e = f.Slice(m.View, "btrfs-candidate", f.Span{Length: n})
	if e != nil {
		return 0, e
	}
	m.Size = n
	limited, e := f.NewVolume(v.ID(), v.Version(), []f.Member{m})
	if e != nil {
		return 0, e
	}
	d, p, e := probe(ctx, limited)
	if e != nil {
		return 0, e
	}
	if d == nil || !p.Matched || p.Unsupported != "" || d.format != primary.format || d.members[primary.dev.id].device != primary.dev {
		return 0, nil
	}
	if e = d.bootstrap(); e != nil {
		if isolated(e) || errors.Is(e, f.ErrRange) || errors.Is(e, f.ErrCorrupt) {
			return 0, nil
		}
		return 0, e
	}
	// Check whether the mandatory chunk root has a system mapping. A stripe
	// on another device can remain absent while locating this member.
	ids := map[uint64]uuid{primary.dev.id: primary.dev.uuid}
	uuids := map[uuid]uint64{primary.dev.uuid: primary.dev.id}
	ends := map[uint64]int64{}
	mapped := false
	for _, chunk := range d.sections {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		mapped = mapped || chunk.logical.Contains(f.Span{Offset: d.chunks, Length: d.node})
		for _, s := range chunk.stripes {
			if u, ok := ids[s.device]; ok && u != s.uuid {
				return 0, nil
			}
			if id, ok := uuids[s.uuid]; ok && id != s.device {
				return 0, nil
			}
			ids[s.device], uuids[s.uuid] = s.uuid, s.device
			if s.device != primary.dev.id {
				ends[s.device] = max(ends[s.device], s.physical.End())
			}
		}
	}
	if !mapped || uint64(len(ids)) > primary.devices {
		return 0, nil
	}
	// The aggregate size must cover all known stripe ends as well as
	// space for at least a primary superblock on unreferenced members.
	left := primary.total - n
	for _, end := range ends {
		if end > left {
			return 0, nil
		}
		left -= end
	}
	if left < int64(primary.devices-uint64(len(ids)))*(mainSuper+superBytes) {
		return 0, nil
	}
	return n, nil
}
