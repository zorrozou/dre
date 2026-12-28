package engine

import (
	"context"
	"fmt"
	"sync"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Capture one deterministic example from the reads a driver actually made.
// A loss elsewhere on the disk cannot explain a negative probe. Conversely
// an unreadable probe does not prove that this filesystem is present.
type probeCoverage struct {
	mu   sync.Mutex
	id   string
	gap  f.Span
	done bool
}

type probeInput struct {
	f.View
	id       string
	coverage *probeCoverage
}

func (in probeInput) Read(ctx context.Context, span f.Span, emit func(f.Piece) error) error {
	return in.View.Read(ctx, span, func(p f.Piece) error {
		if p.State == f.Missing || p.State == f.Unreadable {
			in.coverage.observe(in.id, p.Span)
		}
		return emit(p)
	})
}

func (c *probeCoverage) observe(id string, s f.Span) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.done || !s.Valid() {
		return
	}
	// Stable even if several members were read in parallel.
	if c.id == "" || id < c.id || id == c.id && (s.Offset < c.gap.Offset || s.Offset == c.gap.Offset && s.Length < c.gap.Length) {
		c.id, c.gap = id, s
	}
}

func (c *probeCoverage) inputs(v f.Volume) (f.Volume, error) {
	members := v.Members()
	for i, m := range members {
		if m.View != nil {
			members[i].View = probeInput{m.View, m.ID, c}
		}
	}
	return f.NewVolume(v.ID(), v.Version(), members)
}

// Prepared drivers may retain their view for Open. Close observation before
// scanning. A positive match may legitimately use a redundant header.
func (c *probeCoverage) finish(matched bool) []f.Finding {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.done = true
	if matched || c.id == "" {
		return nil
	}
	return []f.Finding{{
		Check: "filesystem probe coverage", Result: "incomplete",
		Reason: fmt.Sprintf("probe encountered unreadable bytes on member %s at %s; no match does not establish absence", c.id, c.gap),
	}}
}
