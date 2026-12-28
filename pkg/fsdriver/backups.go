package fsdriver

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"strings"

	c "github.com/zorrozou/dre/internal/contracts"
)

// BackupHeader is valid only during the synchronous callback. The driver
// verifies signature, checksum, self-location, identity and dimensions.
// Stable must encode the layout and identity unambiguously, excluding
// counters, health, mount time, copy number and the page checksum.
type BackupHeader struct {
	VolumeID        string
	Size, BlockSize int64
	Fields          map[string]uint64
	Stable, Page    []byte
	Offset          int64
	Slot            uint64 // zero only for the primary
}

// BackupProber inventories all supported headers for a single member.
// Emit in increasing, non-overlapping byte order. Do not infer that the
// current header, the largest group or the newest timestamp wins.
type BackupProber interface {
	Driver
	ProbeBackups(context.Context, Volume, func(BackupHeader) error) error
}

type BackupLayout = c.BackupLayout
type BackupCopy = c.BackupCopy

func validParameter(name string) bool {
	if len(name) == 0 || len(name) > 48 {
		return false
	}
	for _, b := range []byte(name) {
		if !(b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '_') {
			return false
		}
	}
	return true
}

type layoutKey struct{ volume, digest string }
type checkedLayout struct {
	index  int
	stable []byte
	slots  map[uint64]bool
}

func (x *checkedLayout) accepts(h BackupHeader, r BackupLayout) bool {
	return bytes.Equal(x.stable, h.Stable) && maps.Equal(r.Fields, h.Fields) && r.Size == h.Size && r.BlockSize == h.BlockSize && !x.slots[h.Slot]
}

// SurveyBackups re-reads the evidence from the authorized member. A primary
// can corroborate identity, but cannot contribute to the two-backup count.
// Never return provisional rows after a read, cancellation or limit error.
func SurveyBackups(ctx context.Context, d BackupProber, v Volume, limit int) ([]BackupLayout, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if d == nil || limit < 1 {
		return nil, ErrRange
	}
	member, e := v.Single()
	if e != nil {
		return nil, e
	}
	var rows []BackupLayout
	groups := make(map[layoutKey]*checkedLayout)
	counts := make(map[string]int)
	var end int64
	primary := false
	var callbackErr error
	remaining := int64(128 << 20)
	stableBytes := 0
	stableBudget := 128 << 20
	// Bound the number of observations and total bytes compared, even
	// when a damaged image contains many individually valid layouts.
	capacity := min(limit, 65536)
	observe := func(h BackupHeader) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		if capacity <= 0 {
			return ErrBudget
		}
		capacity--
		w := Span{Offset: h.Offset, Length: int64(len(h.Page))}
		if !w.Valid() || w.Offset < end || w.End() > h.Size || h.Size > member.Size || h.BlockSize <= 0 || h.BlockSize > 1<<20 || h.Size%h.BlockSize != 0 ||
			h.VolumeID == "" || !ValidText(h.VolumeID, 256) || strings.ContainsAny(h.VolumeID, "\n\r\t") || len(h.Stable) == 0 || len(h.Fields) > 32 || h.Slot == 0 && primary {
			return ErrCorrupt
		}
		if len(h.Stable) > 1<<20 || len(h.Stable) > stableBudget || w.Length > 1<<20 || w.Length > remaining {
			return ErrBudget
		}
		for k := range h.Fields {
			if !validParameter(k) {
				return ErrCorrupt
			}
		}
		remaining -= w.Length
		stableBudget -= len(h.Stable)
		b, ok, e := Exact(ctx, member.View, w.Offset, w.Length)
		if e != nil {
			return e
		}
		if !ok || !bytes.Equal(b, h.Page) {
			return fmt.Errorf("%w: backup header does not match member", c.ErrIdentity)
		}
		end = w.End()
		key := layoutKey{h.VolumeID, geometryDigest(h.Stable)}
		x := groups[key]
		if x == nil {
			stableBytes += len(h.Stable)
			if len(rows) >= 1024 || stableBytes > 16<<20 {
				return ErrBudget
			}
			x = &checkedLayout{index: len(rows), stable: bytes.Clone(h.Stable), slots: make(map[uint64]bool)}
			groups[key] = x
			counts[h.VolumeID]++
			row := BackupLayout{VolumeID: h.VolumeID, LayoutSHA256: key.digest, Size: h.Size, BlockSize: h.BlockSize}
			if len(h.Fields) > 0 {
				row.Fields = maps.Clone(h.Fields)
			}
			rows = append(rows, row)
		}
		r := &rows[x.index]
		if !x.accepts(h, *r) {
			return ErrCorrupt
		}
		x.slots[h.Slot] = true
		rec := BackupCopy{Span: w, Slot: h.Slot, PageSHA256: geometryDigest(b)}
		if h.Slot == 0 {
			primary = true
			r.Primary = &rec
		} else {
			r.Copies = append(r.Copies, rec)
		}
		return nil
	}
	e = d.ProbeBackups(ctx, v, func(h BackupHeader) error {
		if callbackErr == nil {
			callbackErr = observe(h)
		}
		return callbackErr
	})
	if callbackErr != nil {
		return nil, callbackErr
	}
	if e != nil {
		return nil, e
	}
	for i := range rows {
		r := &rows[i]
		switch {
		case counts[r.VolumeID] > 1:
			r.Status = "conflict"
		case len(r.Copies) >= 2:
			r.Status = "corroborated"
		case len(r.Copies) == 1:
			r.Status = "single"
		default:
			r.Status = "primary_only"
		}
	}
	if e = ctx.Err(); e != nil {
		return nil, e
	}
	return rows, nil
}
