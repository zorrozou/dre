package content

// A zero-byte device error can refer to any sector touched by a request.
// Subdivide only the failed window. Remember the exclusive ends of the
// remaining subranges so retries never widen into the next window.
// A 16 MiB unaligned request spans at most 32,769 512-byte units.
type readFailures struct {
	ends  []int64
	probe bool
}

const recoveryUnit int64 = 512

func (f *readFailures) next(at, n int64) int64 {
	for len(f.ends) > 0 {
		end := f.ends[len(f.ends)-1]
		if at < end {
			n = min(n, end-at)
			break
		}
		f.ends = f.ends[:len(f.ends)-1]
	}
	// After a confirmed loss, probe one unit until reads succeed again.
	// This bounds retries in sustained faults without hiding a good prefix.
	if f.probe {
		n = min(n, recoveryUnit-at%recoveryUnit)
	}
	return n
}

func (f *readFailures) split(at, n int64) bool {
	end := at + n
	first, last := at/recoveryUnit, (end-1)/recoveryUnit
	if first == last {
		f.probe = true
		return false
	}
	if len(f.ends) == 0 || f.ends[len(f.ends)-1] != end {
		f.ends = append(f.ends, end)
	}
	mid := (first + (last-first+1)/2) * recoveryUnit
	f.ends = append(f.ends, mid)
	return true
}
