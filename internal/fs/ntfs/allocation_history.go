package ntfs

import (
	"context"
	"errors"
	"fmt"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

// AllocationHistory records retained stream positions from released MFT
// records. A sequence number identifies a record incarnation, not the
// relative order of writes by two different files.
func (Driver) AllocationHistory(ctx context.Context, v f.Volume, p f.Probe, q u.Query, emit func(u.Observation) error) error {
	m, e := v.Single()
	if e != nil || m.ID != q.Member {
		return f.ErrRange
	}
	gap := func(why string) error { return emit(u.Observation{Span: q.Span, Kind: u.HistoryGap, Source: why}) }
	d, e := openTables(ctx, v, p)
	if e != nil {
		if isolated(e) {
			return gap("NTFS historical MFT unavailable")
		}
		return e
	}
	incomplete := 0
	for n := int64(24); n < d.count; n++ {
		if e = ctx.Err(); e != nil {
			return e
		}
		active, e := d.records.bit(ctx, n)
		if e != nil {
			if !isolated(e) {
				return e
			}
			incomplete++
			continue
		}
		if active {
			continue
		}
		r, e := d.read(ctx, n)
		if e != nil {
			if !isolated(e) {
				return e
			}
			if !errors.Is(e, errUnused) {
				incomplete++
			}
			continue
		}
		if r.live() {
			incomplete++
			continue
		}
		if r.directory() || r.seq == 0 {
			continue
		}
		if r.base != 0 {
			incomplete++
			continue
		}
		if !r.unlisted() {
			var rejected listIssues
			r, rejected, e = d.expand(ctx, r)
			if e != nil {
				if !isolated(e) {
					return e
				}
				incomplete++
				continue
			}
			incomplete += rejected.total()
		}
		for _, a := range r.attrs {
			if a.kind != dataAttr || !a.nonresident || a.size == 0 || a.initialized == 0 {
				continue
			}
			if a.flags&^uint16(0x8001) != 0 {
				incomplete++
				continue
			}
			var runs []f.Run
			label := "initialized data"
			if a.flags&1 == 0 {
				runs, e = d.decodeRuns(a, m.ID)
			} else {
				label = "compressed storage"
				runs, e = d.compressionParts(a)
				if e == nil {
					// Any stored clusters after a sparse suffix must start on the
					// boundary of the next compression unit, never in its padding.
					frame := d.cluster * standardUnitClusters
					for j, r := range runs {
						if j > 0 && r.State == f.Data && runs[j-1].State == f.Zero && r.Offset%frame != 0 {
							e = f.ErrCorrupt
							break
						}
					}
				}
			}
			if e != nil {
				if !isolated(e) {
					return e
				}
				incomplete++
				continue
			}
			owner := fmt.Sprintf("%d/%d/%d", n, r.seq, u16(a.bytes, 14))
			if a.carrier != nil {
				owner += fmt.Sprintf("/%d/%d", a.carrier.number, a.carrier.seq)
			}
			for _, run := range runs {
				if run.State == f.Missing {
					incomplete++
				}
				if run.State != f.Data {
					continue
				}
				w, ok := q.Clip(f.Span{Offset: run.Physical, Length: run.Length})
				if !ok {
					continue
				}
				if e = emit(u.Observation{Span: w, Kind: u.Claimed, Owner: owner, Source: "NTFS released MFT/sequence/attribute " + owner + " " + label, Confirmed: true}); e != nil {
					return e
				}
			}
		}
	}
	if incomplete > 0 {
		return gap(fmt.Sprintf("NTFS incomplete retained records or attributes: %d", incomplete))
	}
	return nil
}
