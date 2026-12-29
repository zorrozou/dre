package content

import (
	"context"
	"time"

	c "github.com/zorrozou/dre/internal/contracts"
)

// Every logical route to a member shares its physical admission clock.
// Different members never wait for one another's quota. A zero rate
// keeps the ordinary untimed read path.
func NewPacedJobMeter(limit int64, rates map[string]int64) (*Meter, error) {
	m := NewJobMeter(limit)
	if len(rates) == 0 {
		return m, nil
	}
	m.pace = make(map[string]*readPacer, len(rates))
	for id, bps := range rates {
		if id == "" || bps < 0 {
			return nil, c.ErrRange
		}
		if bps > 0 {
			m.pace[id] = &readPacer{bps: bps, turn: make(chan struct{}, 1)}
		}
	}
	return m, nil
}

type readPacer struct {
	bps  int64
	turn chan struct{}
	due  time.Time
}

// Charge the requested length before each ReadAt, including failed
// attempts and retries. This does not change window or fault boundaries.
// A small credit for timer jitter keeps streams of tiny reads usable
// without allowing an idle input to accumulate a long burst.
func (p *readPacer) wait(ctx context.Context, n int64) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case p.turn <- struct{}{}:
	}
	defer func() { <-p.turn }()
	if err := ctx.Err(); err != nil {
		return err
	}
	now := time.Now()
	at := p.due
	if at.IsZero() {
		at = now
	} else if now.Sub(at) > 5*time.Millisecond {
		at = now.Add(-5 * time.Millisecond)
	}
	// A physical read is at most 16 MiB. Round up to the next nanosecond
	// without adding a potentially very large user-supplied rate.
	cost := time.Duration(1 + (n*int64(time.Second)-1)/p.bps)
	due := at.Add(cost)
	if d := due.Sub(now); d > 0 {
		timer := time.NewTimer(d)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	p.due = due
	return nil
}
