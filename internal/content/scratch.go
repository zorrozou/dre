package content

import "sync"

const (
	minScratch         = 32 << 10
	minFragmentScratch = 512
	maxScratch         = 1 << 20
)

// This is a one-slot cache, not a limit on simultaneous readers. Never
// hold its lock during I/O, clearing, allocation, or a consumer callback.
// An overlapping or recursive read gets a different slice.
type readScratch struct {
	mu    sync.Mutex
	spare []byte
	// Set once when creating a job that walks many small ranges.
	fragments bool
}

func (r *readScratch) borrow(size int64) []byte {
	r.mu.Lock()
	b := r.spare
	if int64(cap(b)) >= size {
		r.spare = nil
		r.mu.Unlock()
		return b[:size]
	}
	r.mu.Unlock()
	return make([]byte, size)
}

func (r *readScratch) release(b []byte) {
	// The spare may next serve another member of this job. Neither callbacks
	// nor ReaderAt get capacity beyond their working range.
	clear(b)
	r.mu.Lock()
	if cap(b) > cap(r.spare) {
		r.spare = b[:0]
	}
	r.mu.Unlock()
}

// NewFragmentedJobMeter retains the usual single job-local spare, also
// lending it to short reads down to one 512-byte sector. It does not
// align or expand reads or change read admission, pacing or failures.
func NewFragmentedJobMeter(limit int64, rates map[string]int64) (*Meter, error) {
	m, e := NewPacedJobMeter(limit, rates)
	if e != nil {
		return nil, e
	}
	m.scratch.fragments = true
	return m, nil
}
func (r *readScratch) eligible(n int64) bool {
	return n <= maxScratch && (n >= minScratch || r.fragments && n >= minFragmentScratch)
}
