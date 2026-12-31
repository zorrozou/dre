package ntfs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Keep the alternate bootstrap opt-in. In particular, never give an
// allocation consumer evidence from a possible remnant of an older volume.
type tailDriver struct{ directoryPages, rootPages, bitmapMirror bool }

var _ f.MethodSelector = Driver{}

func (Driver) Methods() []string {
	return []string{"backup-boot", "bitmap-mirror", "directory-index", "root-index", "standard"}
}
func (Driver) SelectMethods(names []string) (f.Driver, error) {
	if len(names) == 0 {
		return nil, f.ErrRange
	}
	var primary, tail, pages, root, mirror bool
	for _, s := range names {
		switch {
		case s == "bitmap-mirror" && !primary && !mirror:
			mirror = true
		case s == "standard" && !primary && !tail && !mirror:
			primary = true
		case s == "backup-boot" && !primary && !tail:
			tail = true
		case s == "root-index" && !root:
			root = true
		case s == "directory-index" && !pages:
			pages = true
		default:
			return nil, f.ErrRange
		}
	}
	if tail {
		return tailDriver{directoryPages: pages, rootPages: root, bitmapMirror: mirror}, nil
	}
	if mirror {
		return bitmapMirrorDriver{directoryPages: pages, rootPages: root}, nil
	}
	return Driver{directoryPages: pages, rootPages: root}, nil
}

func (tailDriver) Spec() f.Spec         { return Driver{}.Spec() }
func (tailDriver) Features() f.Features { return Driver{}.Features() }

func validTail(b []byte, n int64) (geometry, bool) {
	if len(b) < 512 || len(b) > 4096 || n <= int64(len(b)) || n%int64(len(b)) != 0 {
		return geometry{}, false
	}
	g, p, _ := decodeBoot(b, n)
	if !p.Matched || p.Unsupported != "" || g.sector != int64(len(b)) || g.limit != n-g.sector {
		return geometry{}, false
	}
	if !(b[0] == 0xeb && b[2] == 0x90 || b[0] == 0xe9) || b[21] != 0xf8 || u64(b, 72) == 0 || u64(b, 72) == ^uint64(0) {
		return geometry{}, false
	}
	for _, w := range [][]byte{b[14:21], b[22:24], b[32:36], b[65:68], b[69:72]} {
		if len(bytes.Trim(w, "\x00")) != 0 {
			return geometry{}, false
		}
	}
	span := max(g.cluster, 4*g.recordSize)
	if g.indexSize == 0 || span > g.limit-g.mft || span > g.limit-g.mirror || min(g.mft, g.mirror)+span > max(g.mft, g.mirror) {
		return geometry{}, false
	}
	return g, true
}

// A missing first sector is different from a conflict. Check even the
// surviving part of a torn sector. Permit complete erasure, or an exact
// match except for unavailable bytes and a failed two-byte signature.
func checkOrigin(ctx context.Context, m f.Member, b []byte) (string, error) {
	var seen int64
	empty, same, missing := true, true, false
	err := m.View.Read(ctx, f.Span{Length: int64(len(b))}, func(p f.Piece) error {
		if !p.Span.Valid() || p.Offset != seen || p.End() > int64(len(b)) {
			return f.ErrCorrupt
		}
		seen = p.End()
		switch p.State {
		case f.Missing, f.Unreadable:
			if len(p.Bytes) != 0 {
				return f.ErrCorrupt
			}
			missing = true
		case f.Zero, f.Data, f.Rebuilt, f.Decoded:
			if int64(len(p.Bytes)) != p.Length {
				return f.ErrCorrupt
			}
			for j, value := range p.Bytes {
				i := int(p.Offset) + j
				if value != 0 {
					empty = false
				}
				if i != 510 && i != 511 && value != b[i] {
					same = false
				}
			}
		default:
			return f.ErrCorrupt
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if seen != int64(len(b)) {
		return "", f.ErrCorrupt
	}
	if empty {
		return "blank or missing primary, serial from tail only", nil
	}
	if !same {
		return "", nil
	}
	if missing {
		return "matching available primary bytes", nil
	}
	return "matching primary except signature", nil
}

func tailBoot(ctx context.Context, m f.Member) (geometry, f.Probe, error) {
	var found geometry
	p := f.Probe{Reason: "no NTFS backup at the exact end of the authorized range"}
	if e := ctx.Err(); e != nil {
		return geometry{}, p, e
	}
	_, a, e := boot(ctx, m)
	if e != nil {
		return geometry{}, p, e
	}
	if a.Matched && a.Unsupported == "" {
		a.Unsupported = "readable primary NTFS boot requires standard recovery"
		return geometry{}, a, nil
	}
	var sector []byte
	for n := int64(512); n <= 4096 && n <= m.Size; n *= 2 {
		b, ok, e := f.Exact(ctx, m.View, m.Size-n, n)
		if e != nil {
			return geometry{}, p, e
		}
		if !ok {
			continue
		}
		g, ok := validTail(b, m.Size)
		if !ok {
			continue
		}
		if sector != nil {
			p.Reason = "multiple NTFS end-sector layouts"
			return geometry{}, p, nil
		}
		found, sector = g, b
	}
	if sector == nil {
		return geometry{}, p, nil
	}
	origin, e := checkOrigin(ctx, m, sector)
	if e != nil {
		return geometry{}, p, e
	}
	if origin == "" {
		p.Reason = "occupied or conflicting primary NTFS boot sector"
		return geometry{}, p, nil
	}
	p.Matched = true
	p.VolumeID = found.id
	p.BlockSize = found.cluster
	p.Reason = fmt.Sprintf("NTFS end sector at %d, %d bytes, SHA256 %x, %s", found.limit, found.sector, sha256.Sum256(sector), origin)
	return found, p, nil
}

func (tailDriver) Probe(ctx context.Context, v f.Volume) (f.Probe, error) {
	m, e := v.Single()
	if e != nil {
		return f.Probe{}, e
	}
	_, p, e := tailBoot(ctx, m)
	return p, e
}
func (op tailDriver) Open(ctx context.Context, v f.Volume, p f.Probe) (f.Scanner, error) {
	m, e := v.Single()
	if e != nil {
		return nil, e
	}
	g, actual, e := tailBoot(ctx, m)
	if e != nil {
		return nil, e
	}
	if actual != p || !p.Matched || p.Unsupported != "" {
		return nil, f.ErrCorrupt
	}
	d, e := bootstrap(ctx, v, m, g, op.bitmapMirror)
	if e != nil {
		return nil, e
	}
	if d.systemDetail == "" {
		d.systemDetail, e = d.confirmSystem(ctx)
		if e != nil {
			return nil, e
		}
	}
	d.alternate = p.Reason + ", " + d.systemDetail
	if e = d.directories(ctx, Driver{directoryPages: op.directoryPages, rootPages: op.rootPages}); e != nil {
		return nil, e
	}
	return d, nil
}
