package content

import (
	"math"
	"sync"

	c "github.com/zorrozou/dre/internal/contracts"
)

// Meter reserves the total physical read budget across independent readers.
// It never holds a lock during device I/O or caller callbacks.
type Meter struct {
	mu          sync.Mutex
	limit, used int64
	denied      bool
	scratch     *readScratch
	pace        map[string]*readPacer
}

func NewMeter(limit int64) *Meter {
	if limit == 0 {
		limit = math.MaxInt64
	}
	return &Meter{limit: limit}
}
func (m *Meter) ReadBytes() int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.used
}
func (m *Meter) Denied() bool { m.mu.Lock(); defer m.mu.Unlock(); return m.denied }

func (m *Meter) reserve(n int64) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n = min(n, m.limit-m.used)
	if n <= 0 {
		m.denied = true
		return 0, c.ErrBudget
	}
	m.used += n
	return n, nil
}
func (m *Meter) refund(n int64) {
	if n <= 0 {
		return
	}
	m.mu.Lock()
	m.used -= n
	m.mu.Unlock()
}

// NewJobMeter shares a single cleared spare among a job's physical
// inputs. Independent reader views retain no spare.
func NewJobMeter(limit int64) *Meter {
	m := NewMeter(limit)
	m.scratch = &readScratch{}
	return m
}
