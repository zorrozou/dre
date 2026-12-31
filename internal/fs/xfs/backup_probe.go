package xfs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"math"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

var _ f.BackupProber = Driver{}

// Primary superblocks may gain XFS_SB_VERSION_ATTRBIT after mkfs.
// Do not split a layout on that bit. Keep the original page for evidence.
func groupLayout(b []byte) []byte {
	header := bytes.Clone(b[:264])
	header[101] &^= 0x10
	return stableFields(header)
}

// A superblock has no self-address. Require both adjoining AG headers to
// carry its position and dimensions. V5 also requires UUIDs and CRCs.
// This also excludes copies inside files or log transactions.
func (cfg Driver) groupHeader(ctx context.Context, m f.Member, hit f.PageCandidate, limit int64) (geometry, f.BackupHeader, bool, error) {
	var h f.BackupHeader
	b := hit.Bytes
	size := int64(u16(b, 102))
	if !pow2(size) || size < 512 || size > 32768 || hit.Offset%size != 0 || hit.Offset > m.Size-3*size {
		return geometry{}, h, false, nil
	}
	if size > 512 {
		all, ok, e := f.Exact(ctx, m.View, hit.Offset, size)
		if e != nil || !ok {
			return geometry{}, h, false, e
		}
		if !bytes.Equal(all[:512], b) {
			return geometry{}, h, false, f.ErrCorrupt
		}
		b = all
	}
	g, p, e := cfg.decodeSB(b, limit, hit.Offset != 0)
	if e != nil || !p.Matched || p.Unsupported != "" || [16]byte(g.uuid) == [16]byte{} || [16]byte(g.meta) == [16]byte{} {
		return geometry{}, h, false, e
	}
	if int64(1)<<b[120] != g.block || int64(1)<<b[121] != g.sector || int64(1)<<b[122] != g.inodeSize {
		return geometry{}, h, false, nil
	}
	stride := g.block * g.agblocks
	i := hit.Offset / stride
	if hit.Offset%stride != 0 || i >= g.ags || g.agSize(i)*g.block < 3*g.sector {
		return geometry{}, h, false, nil
	}
	d := disk{geometry: g, m: m}
	for _, space := range []bool{true, false} {
		if _, e = d.header(ctx, i, space); e != nil {
			if isolated(e) {
				return geometry{}, h, false, nil
			}
			return geometry{}, h, false, e
		}
	}
	h = f.BackupHeader{
		VolumeID: g.id, Size: g.blocks * g.block, BlockSize: g.block, Offset: hit.Offset, Slot: uint64(i), Page: b, Stable: groupLayout(b),
		Fields: map[string]uint64{"groups": uint64(g.ags), "blocks_count": uint64(g.blocks), "blocks_per_group": uint64(g.agblocks), "sector_size": uint64(g.sector), "inode_size": uint64(g.inodeSize), "log_start": u64(b, 48), "log_blocks": uint64(g.logblocks), "feature_incompat": uint64(u32(b, 216)), "feature_ro_compat": uint64(u32(b, 212))}}
	return g, h, true, nil
}

func (cfg Driver) ProbeBackups(ctx context.Context, v f.Volume, emit func(f.BackupHeader) error) error {
	return cfg.scanGroups(ctx, v, 0, emit)
}
func (cfg Driver) scanGroups(ctx context.Context, v f.Volume, limit int64, emit func(f.BackupHeader) error) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	if emit == nil {
		return f.ErrRange
	}
	m, e := v.Single()
	if e != nil {
		return e
	}
	if limit == 0 {
		limit = m.Size
	}
	if m.Size < 1536 {
		return nil
	}
	plan := f.PagePlan{Sizes: []int64{512}, Marker: []byte("XFSB"), MaxHits: 1 << 18}
	budget := int64(256 << 20)
	accept := func(hit f.PageCandidate) error {
		// Account for up to three extra sector reads per candidate.
		size := int64(u16(hit.Bytes, 102))
		if size >= 512 && size <= 32768 && pow2(size) {
			budget -= 3 * size
			if budget < 0 {
				return f.ErrBudget
			}
		}
		_, h, ok, e := cfg.groupHeader(ctx, m, hit, limit)
		if e != nil || !ok {
			return e
		}
		return emit(h)
	}
	if cfg.knownStride != 0 {
		step := cfg.knownStride
		if !cfg.surviving || step < 512 || step > m.Size || (m.Size-1)/step >= 65536 {
			return f.ErrRange
		}
		bound := m.Size
		if cfg.v4Prefix != nil {
			bound = min(bound, cfg.v4Prefix.length)
		}
		for i := int64(0); i <= (bound-512)/step; i++ {
			page, ok, e := f.Exact(ctx, m.View, i*step, 512)
			if e != nil {
				return e
			}
			if !ok || string(page[:4]) != "XFSB" {
				continue
			}
			if e = accept(f.PageCandidate{Span: f.Span{Offset: i * step, Length: 512}, Bytes: page}); e != nil {
				return e
			}
		}
		return ctx.Err()
	}
	_, e = f.WalkPages(ctx, m.View, f.Span{Length: m.Size}, plan, accept)
	return e
}

// A missing primary is different from a still recognizable other layout.
// Refuse every observed nonzero byte in the first three header sectors.
func emptyPrefix(ctx context.Context, m f.Member, length int64) (bool, error) {
	var at int64
	clear := true
	e := m.View.Read(ctx, f.Span{Length: length}, func(p f.Piece) error {
		if !p.Span.Valid() || p.Offset != at || p.End() > length {
			return f.ErrCorrupt
		}
		at = p.End()
		switch p.State {
		case f.Missing, f.Unreadable:
			if len(p.Bytes) != 0 {
				return f.ErrCorrupt
			}
		case f.Zero, f.Data, f.Rebuilt, f.Decoded:
			if int64(len(p.Bytes)) != p.Length {
				return f.ErrCorrupt
			}
			if len(bytes.Trim(p.Bytes, "\x00")) != 0 {
				clear = false
			}
		default:
			clear = false
		}
		return ctx.Err()
	})
	return clear && at == length, e
}

// Require two mutually consistent, self-locating secondary groups.
// The choice of method determines whether a surviving root is usable.
func (cfg Driver) remainingGeometry(ctx context.Context, v f.Volume, m f.Member) (geometry, f.Probe, error) {
	p := f.Probe{Reason: "no checked XFS allocation groups"}
	stop := func(why string) (geometry, f.Probe, error) { p.Unsupported = why; return geometry{}, p, nil }
	if len(v.Members()) != 1 {
		return geometry{}, p, nil
	}
	if (cfg.v4 && cfg.truncated) != (cfg.v4Prefix != nil) {
		return geometry{}, p, f.ErrCorrupt
	}
	var primaryDigest string
	var seed v4Seed
	if cfg.v4Secondary {
		if !cfg.v4 || !cfg.surviving || !cfg.backup || cfg.truncated || cfg.v4Primary || cfg.v4Owners {
			return geometry{}, p, f.ErrRange
		}
		var err error
		seed, err = cfg.v4SeedAt(ctx, m)
		if err != nil {
			return geometry{}, p, err
		}
		if seed.step == 0 {
			p.Reason = "v4-secondary needs an absent primary and one checked group-one position"
			return geometry{}, p, nil
		}
		if cfg.knownStride != 0 && cfg.knownStride != seed.step {
			return geometry{}, p, f.ErrCorrupt
		}
		cfg.knownStride = seed.step
	}
	if cfg.v4Primary {
		// This is an explicit, exact-volume mode. A primary with no
		// matching adjacent AGF and AGI cannot even supply a stride.
		if !cfg.v4 || !cfg.surviving || !cfg.backup || cfg.truncated {
			return geometry{}, p, f.ErrRange
		}
		if m.Size < 1536 {
			p.Reason = "too short for V4 group zero headers"
			return geometry{}, p, nil
		}
		page, ok, err := f.Exact(ctx, m.View, 0, 512)
		if err != nil {
			return geometry{}, p, err
		}
		if !ok || string(page[:4]) != "XFSB" {
			p.Reason = "v4-primary requires a readable primary superblock"
			return geometry{}, p, nil
		}
		p.Matched = true
		p.VolumeID = fmt.Sprintf("%x", page[32:48])
		p.Reason = "XFS primary at the selected origin, unconfirmed V4 geometry"
		g, h, checked, err := cfg.groupHeader(ctx, m, f.PageCandidate{Span: f.Span{Length: 512}, Bytes: page}, m.Size)
		if err != nil {
			return geometry{}, p, err
		}
		if !checked || h.Size != m.Size || h.Slot != 0 {
			return stop("v4-primary requires a checked primary, both group zero headers and an exact volume length")
		}
		step := g.block * g.agblocks
		if cfg.knownStride != 0 && cfg.knownStride != step {
			return geometry{}, p, f.ErrCorrupt
		}
		cfg.knownStride = step
		primaryDigest = fmt.Sprintf("%x", sha256.Sum256(h.Page))
	}
	rows, e := f.SurveyBackups(ctx, cfg, v, 65536)
	if e != nil || len(rows) == 0 {
		if e == nil && cfg.v4Primary {
			return stop("declared V4 group headers could not be confirmed")
		}
		return geometry{}, p, e
	}
	if len(rows) != 1 {
		if cfg.v4Primary {
			return stop("conflicting declared XFS group layouts")
		}
		p.Reason = "conflicting or multiple XFS group layouts, cannot identify a single volume"
		return geometry{}, p, nil
	}
	p.VolumeID = rows[0].VolumeID
	p.Matched = true
	p.Reason = "XFS allocation group headers found"
	if rows[0].Status != "corroborated" || !cfg.truncated && !cfg.v4 && rows[0].Primary != nil || rows[0].Size != m.Size {
		return stop("require one exact XFS layout with two secondary groups and a permitted origin")
	}
	row := rows[0]
	if cfg.v4Prefix != nil && !cfg.v4Prefix.accepts(row) {
		return stop("require stable, complete header triples throughout the V4 prefix")
	}
	if cfg.v4Secondary && !seed.matches(row) {
		return stop("v4-secondary requires every checked secondary and no occupied primary")
	}
	if cfg.v4Primary && (row.Primary == nil || row.Primary.PageSHA256 != primaryDigest ||
		int64(row.Fields["groups"]) != int64(len(row.Copies))+1 ||
		int64(row.Fields["blocks_per_group"])*row.BlockSize != cfg.knownStride) {
		return stop("v4-primary requires every declared group header and a stable primary")
	}
	sector := int64(row.Fields["sector_size"])
	// Check even the secondary slots that could not supply a pair. A
	// checksummed conflicting layout is never outvoted by other groups.
	slots := make([]f.GeometryCopy, 0, row.Fields["groups"]-1)
	stride := int64(row.Fields["blocks_per_group"]) * row.BlockSize
	for i := int64(1); i < int64(row.Fields["groups"]); i++ {
		if cfg.v4Prefix != nil && i*stride > cfg.v4Prefix.length-sector {
			break
		}
		if i*stride > m.Size-sector {
			return stop("incomplete secondary sector")
		}
		slots = append(slots, f.GeometryCopy{Slot: uint64(i), Span: f.Span{Offset: i * stride, Length: sector}})
	}
	witness := make([]byte, row.Fields["groups"])
	for _, c := range row.Copies {
		witness[c.Slot] = 1
	}
	var g geometry
	var root uint64
	var roots int
	invalid := false
	reread := 0
	result, e := f.CheckGeometry(ctx, m.View, slots, 2, func(_ context.Context, loc f.GeometryCopy, b []byte) ([]byte, string, error) {
		if cfg.v4Secondary {
			if reread >= len(row.Copies) || loc.Slot != row.Copies[reread].Slot || fmt.Sprintf("%x", sha256.Sum256(b)) != row.Copies[reread].PageSHA256 {
				invalid = true
			}
			reread++
		}
		if string(b[:4]) != "XFSB" || !cfg.v4 && !checked(b, 224) {
			return nil, "missing or damaged secondary", nil
		}
		candidate, h, err := cfg.decodeSB(b, m.Size, true)
		if err != nil {
			return nil, "", err
		}
		if !h.Matched || h.Unsupported != "" || candidate.external || candidate.rtBlocks != 0 || candidate.id != row.VolumeID || candidate.blocks*candidate.block != m.Size || candidate.block*candidate.agblocks != stride || candidate.sector != sector || u16(b, 176) != 0 || u32(b, 208) != 0 || u32(b, 212)&^uint32(15) != 0 {
			invalid = true
		} else {
			if candidate.root != 0 {
				if root != 0 && root != candidate.root {
					invalid = true
				}
				root = candidate.root
				if witness[loc.Slot] != 0 {
					roots++
				}
			}
			g = candidate
		}
		return groupLayout(b), "", nil
	})
	if e != nil {
		return geometry{}, p, e
	}
	if cfg.v4Secondary && reread != len(row.Copies) {
		return stop("missing V4 secondary on reread")
	}
	if invalid || result.Conflict || result.LayoutSHA256 != row.LayoutSHA256 || g.block == 0 || roots == 0 || cfg.v4 && roots < 2 || root == 0 || root>>(g.agbits+g.inobits) != 0 {
		return stop("inconsistent secondary geometry or missing group zero root number")
	}
	g.root = root
	g.rbm, g.rsum = math.MaxUint64, math.MaxUint64
	g.quotas = [3]uint64{}
	g, rooted, origin, e := cfg.confirmOrigin(ctx, m, row, g)
	if e != nil {
		return geometry{}, p, e
	}
	if g.block == 0 {
		return stop(origin)
	}
	if cfg.v4Primary {
		// Bind Prepare, Open and any resume to the same primary bytes.
		b, ok, err := f.Exact(ctx, m.View, 0, g.sector)
		if err != nil {
			return geometry{}, p, err
		}
		if !rooted || !ok || fmt.Sprintf("%x", sha256.Sum256(b)) != primaryDigest {
			return stop("changed V4 primary during group verification")
		}
		if cfg.v4Owners {
			g.v4OwnerSB = bytes.Clone(b)
		}
		origin = fmt.Sprintf("checked primary SHA256 %s, declared slots only, no off-stride search", primaryDigest)
	}
	if cfg.v4Secondary {
		if rooted != seed.paired {
			return stop("group zero changed during V4 secondary check")
		}
		origin += ", " + seed.summary(row)
	}
	if cfg.v4Prefix != nil {
		note, err := cfg.v4Prefix.verify(ctx, m, row, result)
		if err != nil {
			return geometry{}, p, err
		}
		if note == "" {
			return stop("changed or conflicting captured V4 sector")
		}
		origin += note
	}
	g.remaining = make([]bool, g.ags)
	if rooted {
		g.remaining[0] = true
		witness[0] = 1
	}
	for _, c := range row.Copies {
		g.remaining[c.Slot] = true
	}
	if !g.remaining[g.logstart/g.agblocks] {
		return stop("internal log group not independently checked")
	}
	p.VolumeID = g.id
	p.BlockSize = g.block
	flavor := "v5"
	if g.v4 {
		flavor = "v4 without metadata CRCs"
	}
	p.Reason = fmt.Sprintf("XFS %s surviving groups, %s, %d/%d checked secondary AG pairs, stride %d, sector %d, root number %d, layout SHA256 %s, group set SHA256 %x", flavor, origin, len(row.Copies), g.ags-1, stride, sector, root, row.LayoutSHA256, sha256.Sum256(witness))
	return g, p, nil
}
