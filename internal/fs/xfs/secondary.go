package xfs

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"math"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// An intact inode allocation header in AG 0 constrains the sector size,
// metadata UUID and the stride in filesystem blocks. None is inferred from
// unverified bytes in the primary superblock.
type firstAG struct {
	sector, blocks int64
	meta           [16]byte
}

func firstGroup(ctx context.Context, m f.Member) (firstAG, bool, error) {
	var out firstAG
	for sector := int64(512); sector <= 32768 && sector <= m.Size/3; sector *= 2 {
		b, ok, e := f.Exact(ctx, m.View, 2*sector, sector)
		if e != nil {
			return firstAG{}, false, e
		}
		if !ok || string(b[:4]) != "XAGI" || u32(b, 4) != 1 || u32(b, 8) != 0 || u32(b, 12) < 8 || !checked(b, 312) {
			continue
		}
		if out.sector != 0 {
			return firstAG{}, false, nil
		}
		out = firstAG{sector, int64(u32(b, 12)), [16]byte(b[296:312])}
	}
	return out, out.sector != 0 && out.meta != [16]byte{}, nil
}

// Check all possible secondary positions at the finest plausible stride.
// A checked header must address its own exact position in this view.
// Limit both the number of reads and the sum of sector sizes.
func backupStride(ctx context.Context, m f.Member, a firstAG) (int64, string, error) {
	step := a.blocks * a.sector
	probes := (m.Size - a.sector) / step
	if probes > 131072 || probes > (128<<20)/a.sector {
		return 0, "", f.ErrBudget
	}
	var stride int64
	for n := int64(1); n <= probes; n++ {
		at := n * step
		b, ok, e := f.Exact(ctx, m.View, at, a.sector)
		if e != nil {
			return 0, "", e
		}
		if !ok || string(b[:4]) != "XFSB" || int64(u16(b, 102)) != a.sector || !checked(b, 224) {
			continue
		}
		block := int64(u32(b, 4))
		if !pow2(block) || block < a.sector || block > 65536 || int64(u32(b, 84)) != a.blocks {
			return 0, "conflicting checked XFS geometry", nil
		}
		candidate := block * a.blocks
		if at%candidate != 0 || stride != 0 && stride != candidate {
			return 0, "conflicting checked XFS position", nil
		}
		stride = candidate
	}
	if stride == 0 {
		return 0, "no valid secondary XFS headers", nil
	}
	return stride, "", nil
}

// XFS secondary sectors do not generally contain identical root, realtime
// metadata inode numbers, quotas, counters, LSN or mkfs progress. Compare
// physical geometry, persistent features, UUIDs, log and inode dimensions.
// Check the root independently, including the null sentinel on older copies.
func stableFields(b []byte) []byte {
	return bytes.Join([][]byte{b[:56], b[80:108], b[120:126], b[180:220], b[248:264]}, nil)
}

func (cfg Driver) geometryFor(ctx context.Context, v f.Volume, m f.Member) (geometry, f.Probe, error) {
	if cfg.surviving {
		return cfg.remainingGeometry(ctx, v, m)
	}
	if !cfg.backup {
		return cfg.primarySB(ctx, m)
	}
	p := f.Probe{Reason: "no independently verified XFS group zero"}
	stop := func(why string) (geometry, f.Probe, error) {
		if p.Matched {
			p.Unsupported = why
		} else {
			p.Reason = why
		}
		return geometry{}, p, nil
	}
	fail := func(e error) (geometry, f.Probe, error) { return geometry{}, f.Probe{}, e }
	if len(v.Members()) != 1 {
		return stop("secondary geometry requires a single XFS data volume")
	}
	a, ok, e := firstGroup(ctx, m)
	if e != nil {
		return fail(e)
	}
	if !ok {
		return stop(p.Reason)
	}
	p.Matched = true
	p.VolumeID = hex.EncodeToString(a.meta[:])
	p.Reason = "XFS AGI at group zero, primary identity not verified"
	main, available, e := f.Exact(ctx, m.View, 0, a.sector)
	if e != nil {
		return fail(e)
	}
	if !available {
		magic, seen, err := f.Exact(ctx, m.View, 0, 4)
		if err != nil {
			return fail(err)
		}
		if seen && string(magic) != "XFSB" && u32(magic, 0) != 0 {
			return stop("unrecognized occupied primary header")
		}
	}
	if available {
		if string(main[:4]) == "XFSB" {
			if int64(u16(main, 102)) != a.sector {
				return stop("primary sector size differs from group zero")
			}
			if checked(main, 224) {
				return stop("checksummed primary present, do not replace with secondary geometry")
			}
			// A damaged primary cannot confirm a repair state, but do not
			// use another copy to clear a visible warning either.
			if u32(main, 216)&sbNeedsRepair != 0 {
				return stop("damaged XFS primary may be marked NEEDSREPAIR")
			}
			if u16(main, 100)&15 != 5 {
				return stop("primary is not recognizable as XFS v5")
			}
		} else if !bytes.Equal(main[:4], []byte{0, 0, 0, 0}) {
			return stop("unrecognized occupied primary header")
		}
	}
	stride, why, e := backupStride(ctx, m, a)
	if e != nil {
		return fail(e)
	}
	if why != "" {
		return stop(why)
	}
	ags := (m.Size-1)/stride + 1
	if ags < 3 || ags > 65536 {
		return stop("need two distinct secondary XFS groups within the volume")
	}
	var slots []f.GeometryCopy
	for i := int64(1); i < ags; i++ {
		at := i * stride
		if at > m.Size-a.sector {
			return stop("truncated final allocation group")
		}
		slots = append(slots, f.GeometryCopy{Slot: uint64(i), Span: f.Span{Offset: at, Length: a.sector}})
	}
	var g geometry
	var invalid string
	var root uint64
	var roots int
	result, e := f.CheckGeometry(ctx, m.View, slots, 2, func(_ context.Context, loc f.GeometryCopy, b []byte) ([]byte, string, error) {
		if string(b[:4]) != "XFSB" || !checked(b, 224) {
			return nil, "invalid secondary magic or checksum", nil
		}
		candidate, h, err := decodeSB(b, m.Size, true)
		if err != nil {
			return nil, "", err
		}
		if !h.Matched || h.Unsupported != "" {
			invalid = "unsupported checked secondary header: " + h.Unsupported
		} else if candidate.sector != a.sector || candidate.agblocks != a.blocks || candidate.block*candidate.agblocks != stride ||
			candidate.ags != ags || candidate.blocks*candidate.block != m.Size || candidate.external || candidate.rtBlocks != 0 ||
			!bytes.Equal(candidate.meta, a.meta[:]) || bytes.Equal(candidate.uuid, make([]byte, 16)) || u16(b, 176) != 0 ||
			u32(b, 208) != 0 || u32(b, 212)&^uint32(15) != 0 {
			invalid = "secondary headers must match the exact data volume, AGI identity and supported internal-log geometry"
		} else {
			if candidate.root != 0 {
				if root != 0 && root != candidate.root {
					invalid = "conflicting secondary root inode numbers"
				}
				root = candidate.root
				roots++
			}
			if g.block == 0 {
				g = candidate
			}
		}
		return stableFields(b), "", nil
	})
	if e != nil {
		return fail(e)
	}
	if result.Conflict {
		return stop("conflicting checksummed secondary XFS layouts")
	}
	if invalid != "" {
		return stop(invalid)
	}
	if result.LayoutSHA256 == "" {
		return stop("fewer than two checked secondary XFS superblocks")
	}
	if root == 0 || root>>(g.agbits+g.inobits) != 0 {
		return stop("no unambiguous root in group zero")
	}
	g.root = root
	g.rbm, g.rsum = math.MaxUint64, math.MaxUint64
	g.quotas = [3]uint64{}
	d := disk{geometry: g, m: m, vol: v, groups: make([]ag, g.ags)}
	pairs := 0
	var samples []uint64
	for _, item := range result.Proofs {
		if item.Verdict != f.ReplicaChecked {
			continue
		}
		i := int64(item.Copy.Slot)
		complete := true
		for _, space := range []bool{false, true} {
			if _, e = d.header(ctx, i, space); e != nil {
				if !isolated(e) {
					return fail(e)
				}
				complete = false
			}
		}
		if complete {
			pairs++
			if len(samples) < 8 {
				samples = append(samples, item.Copy.Slot)
			}
		}
	}
	if pairs < 2 {
		return stop("fewer than two matching secondary AGI and AGF pairs")
	}
	if e = d.tree(ctx, 0, false); e != nil {
		if !isolated(e) {
			return fail(e)
		}
		return stop("unverified group zero inode tree")
	}
	if !d.allocated(g.root) {
		return stop("root inode is not positively allocated")
	}
	in, e := d.inodeAt(ctx, g.root)
	if e != nil && !isolated(e) {
		return fail(e)
	}
	if e != nil || in.mode != directory || in.links == 0 {
		return stop("invalid root directory inode")
	}
	p.VolumeID = g.id
	p.BlockSize = g.block
	p.Reason = fmt.Sprintf("XFS v5 secondary geometry, primary unavailable, %d/%d checked, %d AG pairs including %v, stride %d, sector %d, root %d from %d headers, layout SHA256 %s, volatile counters ignored", result.Usable, len(slots), pairs, samples, stride, g.sector, g.root, roots, result.LayoutSHA256)
	return g, p, nil
}
