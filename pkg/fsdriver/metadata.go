package fsdriver

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"sync"

	"github.com/zorrozou/dre/internal/content"
)

// PageLimits apply to one reader and its immutable input volume. Expansion
// is charged at the declared maximum on each miss, including failed attempts.
// Retain bounds the logical size of retained evidence plus decoded data.
// A zero Retain disables retention. Open pages held by callers are separate.
type PageLimits struct {
	Units     int
	Expansion int64
	Retain    int64
}

type PageStats struct {
	Loads     int
	Hits      int
	Evictions int
	Reserved  int64
	Retained  int64
	Entries   int
}

// PageReader decodes complete metadata units. It does not interpret a
// filesystem's header, tree ordering, record length, or checksum rules.
type PageReader struct {
	volume  Volume
	limits  PageLimits
	mu      sync.Mutex
	stats   PageStats
	items   map[string]*list.Element
	queue   list.List
	running map[string]chan struct{}
}

type pageItem struct {
	key  string
	cost int64
	view View
}

func NewPageReader(v Volume, lim PageLimits) (*PageReader, error) {
	if v.ID() == "" || !ValidText(v.ID(), 1024) || !ValidText(v.Version(), 1024) || lim.Units < 1 || lim.Units > 1<<20 || lim.Expansion < 1 || lim.Retain < 0 || lim.Retain > 1<<30 {
		return nil, ErrRange
	}
	return &PageReader{volume: v, limits: lim, items: make(map[string]*list.Element), running: make(map[string]chan struct{})}, nil
}

func (r *PageReader) Stats() PageStats {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stats
}

// Open reads a complete compressed metadata page and returns a zero-based view.
// Scope distinguishes roots, snapshots and other independent metadata sets.
// Use a nonzero MinDecoded for a variable-length final page. Skip must be 0.
// A caller can use Exact or View.Read to access bytes and the input proof.
func (r *PageReader) Open(ctx context.Context, scope string, u Unit, historical bool) (View, error) {
	if r == nil || r.volume.ID() == "" || scope == "" || !ValidText(scope, 1024) || u.Skip != 0 || len(u.Inputs) > 256 {
		return nil, ErrRange
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	for _, part := range u.Inputs {
		if !ValidText(part.Member, 1024) {
			return nil, ErrRange
		}
	}
	v, e := r.volume.unit("metadata", u, historical)
	if e != nil {
		return nil, e
	}
	// v.Version already binds the volume version, historical mode and every
	// input, size, codec and padding constraint. This cache is never shared
	// between volumes, even when an external driver uses the same volume ID.
	hash := sha256.Sum256([]byte(r.volume.ID() + "\x00" + scope + "\x00" + v.Descriptor().Version))
	key := "page-" + hex.EncodeToString(hash[:])
	for {
		if e = ctx.Err(); e != nil {
			return nil, e
		}
		r.mu.Lock()
		if row := r.items[key]; row != nil {
			r.queue.MoveToFront(row)
			r.stats.Hits++
			page := row.Value.(pageItem).view
			r.mu.Unlock()
			return page, nil
		}
		if done := r.running[key]; done != nil {
			r.mu.Unlock()
			select {
			case <-done:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		if r.stats.Loads >= r.limits.Units || u.DecodedSize > r.limits.Expansion-r.stats.Reserved {
			r.mu.Unlock()
			return nil, ErrBudget
		}
		r.stats.Loads++
		r.stats.Reserved += u.DecodedSize
		r.running[key] = make(chan struct{})
		r.mu.Unlock()
		break
	}
	page, cost, err := content.MaterializeUnit(ctx, v, key)
	r.mu.Lock()
	defer r.mu.Unlock()
	close(r.running[key])
	delete(r.running, key)
	if err != nil {
		return nil, err
	}
	if e = ctx.Err(); e != nil {
		return nil, e
	}
	cost += int64(len(key))
	if cost <= r.limits.Retain {
		for cost > r.limits.Retain-r.stats.Retained {
			last := r.queue.Back()
			item := last.Value.(pageItem)
			delete(r.items, item.key)
			r.queue.Remove(last)
			r.stats.Retained -= item.cost
			r.stats.Evictions++
		}
		r.items[key] = r.queue.PushFront(pageItem{key, cost, page})
		r.stats.Retained += cost
		r.stats.Entries = len(r.items)
	}
	return page, nil
}
