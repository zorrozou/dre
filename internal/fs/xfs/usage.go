package xfs

import (
	"context"
	"fmt"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

func owner(in inode) string   { return fmt.Sprintf("%d/%d/%016x", in.number, in.gen, in.birth) }
func logged(in inode) u.Stamp { return u.Stamp{Timeline: "xlog", Order: in.lsn} }

// A distinct later inode mapping is a competing claim. Even if that owner
// was subsequently deleted, the older bytes no longer have an uncontested
// provenance. Do not interpret a claim as proof of a specific write.
func (s *scanner) claims(ctx context.Context) (*u.Index, error) {
	return s.claimsFor(ctx, s.d.m, false)
}

func (s *scanner) claimsFor(ctx context.Context, member f.Member, realtime bool) (*u.Index, error) {
	d := s.d
	var records []u.Observation
	for _, versions := range s.hist {
		for _, in := range versions {
			if e := ctx.Err(); e != nil {
				return nil, e
			}
			if in.realtime != realtime || in.mode != regular && in.mode != directory || in.format != extents || in.count == 0 || len(in.body) == 0 {
				continue
			}
			ranges, e := d.fork(ctx, in)
			if e != nil {
				if !isolated(e) {
					return nil, e
				}
				continue
			}
			source := fmt.Sprintf("XFS log %016x inode %d generation %d", in.lsn, in.number, in.gen)
			identity := owner(in)
			for _, r := range ranges {
				if r.unwritten {
					continue
				}
				if len(records) >= 1<<19 {
					return nil, f.ErrBudget
				}
				records = append(records, u.Observation{
					Span:   f.Span{Offset: r.physical * d.block, Length: r.length * d.block},
					Source: source, Owner: identity, Kind: u.Claimed, At: logged(in), Confirmed: true,
				})
			}
		}
	}
	return u.New(member.View.Descriptor(), records)
}
