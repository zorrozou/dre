package xfs

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Geometry candidates are read addresses, not evidence of a filesystem.
// When AG 0 has both remaining headers, its length is in filesystem
// blocks, not sectors. Without them we try exact division and a bounded set
// of round-up layouts. A bound can only suppress a result.
type v4Seed struct {
	step, sector int64
	paired       bool
	digest       string
}

func secondarySteps(ctx context.Context, m f.Member) ([]int64, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	if m.Size < 3*8*512 || m.Size%512 != 0 {
		return nil, false, nil
	}
	empty, err := emptyPrefix(ctx, m, 512)
	if err != nil || !empty {
		return nil, false, err
	}
	var steps []int64
	var pair firstAG
	for sec := int64(512); sec <= 32768 && sec <= m.Size/3; sec *= 2 {
		a, ok, e := f.Exact(ctx, m.View, sec, 512)
		if e != nil {
			return nil, false, e
		}
		if !ok || string(a[:4]) != "XAGF" || u32(a, 4) != 1 || u32(a, 8) != 0 || u32(a, 12) < 8 || !v4AGHeader(a, true) {
			continue
		}
		b, ok, e := f.Exact(ctx, m.View, 2*sec, 512)
		if e != nil {
			return nil, false, e
		}
		if !ok || string(b[:4]) != "XAGI" || u32(b, 4) != 1 || u32(b, 8) != 0 || u32(b, 12) != u32(a, 12) || !v4AGHeader(b, false) {
			continue
		}
		if pair.sector != 0 {
			return nil, false, nil
		}
		pair = firstAG{sector: sec, blocks: int64(u32(a, 12))}
	}
	if pair.sector != 0 {
		for block := pair.sector; block <= 65536; block *= 2 {
			step := pair.blocks * block
			if m.Size%block == 0 && step <= (m.Size-1)/2 && (m.Size-1)/step < 65536 {
				steps = append(steps, step)
			}
		}
		return steps, true, nil
	}
	// With a missing first pair the smallest possible header region
	// must be entirely absent. The actual sector size is checked later.
	clear, err := emptyPrefix(ctx, m, 1536)
	if err != nil || !clear {
		return nil, false, err
	}
	units := m.Size / 512
	for groups := int64(3); groups <= 65536 && groups <= units/8; groups++ {
		if groups%1024 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, false, err
			}
		}
		if units%groups == 0 {
			steps = append(steps, m.Size/groups)
		}
		if groups <= 256 {
			for block := int64(512); block <= 65536 && m.Size%block == 0; block *= 2 {
				blocks := m.Size / block
				per := (blocks-1)/groups + 1
				if per >= 8 && per <= (blocks-1)/(groups-1) {
					steps = append(steps, per*block)
				}
			}
		}
	}
	slices.Sort(steps)
	steps = slices.Compact(steps)
	if len(steps) > 4096 {
		return nil, false, f.ErrBudget
	}
	return steps, false, ctx.Err()
}

// The first secondary must self-locate exactly at the trial stride, with
// both AGF and AGI in place. Do not vote across different plausible strides.
func (cfg Driver) v4SeedAt(ctx context.Context, m f.Member) (v4Seed, error) {
	var zero, found v4Seed
	steps, paired, err := secondarySteps(ctx, m)
	if err != nil {
		return zero, err
	}
	expanded := 0
	for _, step := range steps {
		b, ok, err := f.Exact(ctx, m.View, step, 512)
		if err != nil {
			return zero, err
		}
		if !ok || string(b[:4]) != "XFSB" {
			continue
		}
		block := int64(u32(b, 4))
		if !pow2(block) || block < 512 || block > 65536 || int64(u32(b, 84))*block != step {
			continue
		}
		expanded++
		if expanded > 64 {
			return zero, f.ErrBudget
		}
		g, h, valid, err := cfg.groupHeader(ctx, m, f.PageCandidate{Span: f.Span{Offset: step, Length: 512}, Bytes: b}, m.Size)
		if err != nil {
			return zero, err
		}
		if !valid || h.Slot != 1 || h.Size != m.Size || !g.v4 || g.ags < 3 || !paired && g.agblocks != (g.blocks-1)/g.ags+1 {
			continue
		}
		if found.step != 0 {
			return zero, nil
		}
		found = v4Seed{step: step, sector: g.sector, paired: paired, digest: fmt.Sprintf("%x", sha256.Sum256(h.Page))}
	}
	return found, ctx.Err()
}

func (s v4Seed) matches(row f.BackupLayout) bool {
	if row.Primary != nil || len(row.Copies) < 2 || uint64(len(row.Copies))+1 != row.Fields["groups"] ||
		int64(row.Fields["blocks_per_group"])*row.BlockSize != s.step || int64(row.Fields["sector_size"]) != s.sector ||
		row.Copies[0].PageSHA256 != s.digest {
		return false
	}
	for i, copy := range row.Copies {
		if copy.Slot != uint64(i+1) {
			return false
		}
	}
	return true
}

// The digest binds the full ordered set of superblock sectors (including
// counters excluded by groupLayout) across Probe, Prepare and Open.
func (s v4Seed) summary(row f.BackupLayout) string {
	h := sha256.New()
	for _, replica := range row.Copies {
		h.Write([]byte(replica.PageSHA256))
	}
	route := "bounded group-count search"
	if s.paired {
		route = "group zero AGF/AGI"
	}
	return fmt.Sprintf("V4 secondary via %s, declared slots only, no exhaustive search, secondary set SHA256 %x", route, h.Sum(nil))
}
