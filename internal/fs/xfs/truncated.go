package xfs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"math"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Never reinterpret an intact volume or enable this through default
// selection. First locate the declared end using real, complete groups.
// A possibly huge virtual suffix is never included in the discovery pass.
type truncatedDriver struct{ Driver }

var _ f.PreparedDriver = truncatedDriver{}

type shortGeometry struct {
	length, stride int64
	capture        v4Capture
}

func (cfg truncatedDriver) discover(ctx context.Context, v f.Volume) (shortGeometry, f.Probe, error) {
	p := f.Probe{Reason: "no checked, incomplete XFS geometry"}
	if len(v.Members()) != 1 {
		return shortGeometry{}, p, nil
	}
	m, e := v.Single()
	if e != nil {
		return shortGeometry{}, p, e
	}
	var hint shortGeometry
	digest := sha256.New()
	var stable []byte
	var count int
	conflict := false
	// Expand only the limit used for arithmetic on untrusted declarations.
	// The actual sector and AG header reads remain bounded by m.Size.
	e = cfg.scanGroups(ctx, v, math.MaxInt64, func(h f.BackupHeader) error {
		count++
		if cfg.v4 {
			fmt.Fprintf(digest, "%d/%x;", h.Slot, sha256.Sum256(h.Page))
		}
		if count > 65536 {
			return f.ErrBudget
		}
		if len(stable) == 0 {
			stable = bytes.Clone(h.Stable)
			hint = shortGeometry{length: h.Size, stride: h.BlockSize * int64(h.Fields["blocks_per_group"])}
			p.VolumeID = h.VolumeID
		} else if !bytes.Equal(stable, h.Stable) {
			conflict = true
		}
		return nil
	})
	if e != nil || count == 0 {
		return shortGeometry{}, p, e
	}
	if conflict {
		return shortGeometry{}, f.Probe{Reason: "conflicting checked XFS layouts in prefix"}, nil
	}
	p.Matched = true
	p.Reason = "XFS allocation groups in supplied prefix"
	if hint.length <= m.Size {
		p.Unsupported = "truncated recovery requires an incomplete volume"
		return shortGeometry{}, p, nil
	}
	if cfg.v4 && (hint.stride < 512 || m.Size <= 0 || (m.Size-1)/hint.stride < 2) {
		p.Unsupported = "too short for two secondary V4 groups"
		return shortGeometry{}, p, nil
	}
	if cfg.v4 {
		hint.capture = v4Capture{m.Size, fmt.Sprintf("%x", digest.Sum(nil))}
	}
	return hint, p, nil
}

type prefixState struct {
	volume  f.Volume
	member  f.Member
	address *f.TruncatedView
	layout  geometry
	proof   f.Probe
	hint    shortGeometry
}

func (cfg truncatedDriver) inspect(ctx context.Context, v f.Volume, hint shortGeometry) (prefixState, error) {
	var state prefixState
	if e := ctx.Err(); e != nil {
		return state, e
	}
	if hint.length == 0 {
		found, p, e := cfg.discover(ctx, v)
		if e != nil || found.length == 0 {
			state.proof = p
			return state, e
		}
		hint = found
	}
	m, e := v.Single()
	if e != nil {
		return state, e
	}
	projection, e := v.Truncated(ctx, "xfs-prefix", m.ID, hint.length)
	if e != nil {
		return state, e
	}
	ext := projection.Member()
	logical, e := f.NewVolume(v.ID(), ext.Version, []f.Member{ext})
	if e != nil {
		return state, e
	}
	if cfg.v4 {
		if !cfg.truncated || !cfg.backup || !cfg.surviving || cfg.v4Primary || cfg.v4Secondary || cfg.v4Owners ||
			hint.capture.length != m.Size || hint.capture.digest == "" || hint.stride < 512 || hint.stride > m.Size {
			return state, f.ErrCorrupt
		}
		cfg.v4Prefix = &hint.capture
	}
	state.hint = hint
	cfg.knownStride = hint.stride
	g, p, e := cfg.remainingGeometry(ctx, logical, ext)
	if e != nil {
		return state, e
	}
	state.proof = p
	if !p.Matched || p.Unsupported != "" {
		return state, nil
	}
	if g.logstart+g.logblocks > m.Size/g.block {
		state.proof.Unsupported = "incomplete internal log at the end of the captured prefix"
		return state, nil
	}
	state.proof.Reason += fmt.Sprintf(", supplied prefix %d of %d, absent tail %d bytes", m.Size, ext.Size, ext.Size-m.Size)
	state.layout, state.member, state.volume, state.address = g, ext, logical, projection
	return state, nil
}

func (cfg truncatedDriver) Probe(ctx context.Context, v f.Volume) (f.Probe, error) {
	state, e := cfg.inspect(ctx, v, shortGeometry{})
	return state.proof, e
}

func (cfg truncatedDriver) Prepare(ctx context.Context, v f.Volume) (f.Probe, f.StartScanner, error) {
	state, e := cfg.inspect(ctx, v, shortGeometry{})
	if e != nil || state.address == nil {
		return state.proof, nil, e
	}
	p := state.proof
	hint := state.hint
	return p, func(ctx context.Context) (f.Scanner, error) { return cfg.openPrefix(ctx, v, p, hint) }, nil
}

func (cfg truncatedDriver) Open(ctx context.Context, v f.Volume, p f.Probe) (f.Scanner, error) {
	return cfg.openPrefix(ctx, v, p, shortGeometry{})
}
func (cfg truncatedDriver) openPrefix(ctx context.Context, v f.Volume, p f.Probe, hint shortGeometry) (f.Scanner, error) {
	state, e := cfg.inspect(ctx, v, hint)
	if e != nil {
		return nil, e
	}
	if state.address == nil || state.proof != p {
		return nil, f.ErrCorrupt
	}
	scan, e := cfg.openChecked(ctx, state.volume, state.member, state.layout, p)
	if e != nil {
		return nil, e
	}
	return f.ScanFunc(func(ctx context.Context, cursor uint64, limit int) (f.Batch, error) {
		batch, e := scan.Next(ctx, cursor, limit)
		if e != nil {
			return f.Batch{}, e
		}
		for i := range batch.Objects {
			obj := &batch.Objects[i]
			obj.Runs, e = state.address.Translate(ctx, obj.Runs)
			if e != nil {
				return f.Batch{}, e
			}
		}
		return batch, nil
	}), nil
}

// Qualify AG 0 independently. The short-prefix and V4 methods may retain either
// a verified primary or matching AGI/AGF after the primary sector was
// erased. The surviving-groups method always requires full header loss.
func (cfg Driver) confirmOrigin(ctx context.Context, m f.Member, row f.BackupLayout, g geometry) (geometry, bool, string, error) {
	reject := func(why string) (geometry, bool, string, error) { return geometry{}, false, why, nil }
	failed := func(e error) (geometry, bool, string, error) { return geometry{}, false, "", e }
	if row.Primary != nil {
		if !cfg.truncated && !cfg.v4 {
			return reject("valid primary requires an ordinary scan")
		}
		main, p, e := cfg.primarySB(ctx, m)
		if e != nil {
			return failed(e)
		}
		if !p.Matched || p.Unsupported != "" || main.root != g.root || main.id != g.id || main.block != g.block || main.agblocks != g.agblocks || main.blocks != g.blocks || !bytes.Equal(main.meta, g.meta) {
			return reject("primary disagrees with checked secondary groups")
		}
		return main, true, "checked primary", nil
	}
	lost, e := emptyPrefix(ctx, m, 3*g.sector)
	if e != nil {
		return failed(e)
	}
	if lost {
		return g, false, "group zero excluded", nil
	}
	if !cfg.truncated && !cfg.v4 {
		return reject("occupied group zero header area")
	}
	absent, e := emptyPrefix(ctx, m, g.sector)
	if e != nil {
		return failed(e)
	}
	why := "checked group zero without primary"
	if !absent {
		if cfg.v4 {
			return reject("occupied or conflicting V4 primary sector")
		}
		// A recognizable primary with a damaged checksum is not evidence
		// for geometry. Require every stable byte to agree with the replicas.
		b, ok, e := f.Exact(ctx, m.View, 0, g.sector)
		if e != nil {
			return failed(e)
		}
		if !ok || string(b[:4]) != "XFSB" || checked(b, 224) || fmt.Sprintf("%x", sha256.Sum256(groupLayout(b))) != row.LayoutSHA256 || u64(b, 56) != g.root || u16(b, 176) != 0 || b[126] != 0 {
			return reject("occupied or conflicting primary sector")
		}
		why = "checked group zero, primary checksum invalid"
	}
	d := disk{geometry: g, m: m}
	for _, space := range []bool{true, false} {
		if _, e = d.header(ctx, 0, space); e != nil {
			if !isolated(e) {
				return failed(e)
			}
			return reject("insufficient AGF or AGI in group zero")
		}
	}
	return g, true, why, nil
}

func (g geometry) detached() bool { return g.remaining != nil && !g.remaining[0] }
