package content

import "sync"

const (
	minScratch = 32 << 10
	maxScratch = 1 << 20
)

// This is a one-slot cache, not a limit on simultaneous readers. Never
// hold its lock during I/O, clearing, allocation, or a consumer callback.
// An overlapping or recursive read gets a different slice.
type readScratch struct {
	mu    sync.Mutex
	spare []byte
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
