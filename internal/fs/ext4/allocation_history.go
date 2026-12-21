package ext4

import (
	"context"
	"errors"
	"fmt"

	"github.com/zorrozou/dre/internal/fs/ext4/jbd2"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

// AllocationHistory exposes retained, validated transaction targets and
// bitmap transitions only. No inode or directory walk is needed here.
func (Driver) AllocationHistory(ctx context.Context, v f.Volume, p f.Probe, q u.Query, emit func(u.Observation) error) error {
	m, e := dataMember(v)
	if e != nil || m.ID != q.Member {
		return f.ErrRange
	}
	gap := func(why string) error { return emit(u.Observation{Span: q.Span, Kind: u.HistoryGap, Source: why}) }
	d, e := openDisk(ctx, m, p)
	if e != nil {
		if isolated(e) {
			return gap("ext4 descriptors unavailable")
		}
		return e
	}
	s := &scanner{d: d, vol: v}
	h, e := s.journal(ctx)
	if e != nil {
		if isolated(e) || errors.Is(e, jbd2.ErrUnsupported) {
			return gap("unsupported, corrupt or unavailable ext4 journal")
		}
		return e
	}
	if h.problem != "" {
		if e = gap(h.problem); e != nil {
			return e
		}
	}
	if h.usage == nil {
		return nil
	}
	if len(h.index.Transactions) == 0 {
		return gap("no retained committed JBD2 sequence")
	}
	identity := d.id
	if h.external != "" {
		identity += fmt.Sprintf("/%x", d.journalUUID)
	}
	timeline := fmt.Sprintf("jbd2/%s/%d/%d", identity, h.index.Transactions[0].Sequence, h.index.Transactions[len(h.index.Transactions)-1].Sequence)
	return h.usage.Visit(ctx, m.View.Descriptor(), q.Span, func(_ int, r u.Observation) error {
		r.At.Timeline = timeline
		return emit(r)
	})
}
