package carve_test

import (
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zorrozou/dre/internal/carve"
	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
)

type delayedFile struct {
	*os.File
	delay time.Duration
	calls atomic.Int64
}

func (f *delayedFile) ReadAt(buf []byte, pos int64) (int, error) {
	f.calls.Add(1)
	if f.delay > 0 {
		time.Sleep(f.delay)
	}
	return f.File.ReadAt(buf, pos)
}

// Optional paired measurements. Simulate latency before each real positional
// read. Never treat the artificial delay as a physical drive measurement.
func TestShardedSearchTiming(t *testing.T) {
	if os.Getenv("DRE_REMOTE_LAB") != "1" || os.Getenv("DRE_SHARD_TIMING") != "1" {
		t.Skip("lab timing")
	}
	const piece = 256 << 10
	b := make([]byte, 16*piece)
	var starts []int64
	for off := piece - 1; off < len(b)-4; off += piece {
		starts = append(starts, int64(off))
		copy(b[off:], "DATA")
	}
	path := filepath.Join(t.TempDir(), "input")
	if e := os.WriteFile(path, b, 0400); e != nil {
		t.Fatal(e)
	}
	f, e := os.Open(path)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	d := driver.Driver{Name: "marker", Header: "DATA"}
	w := c.Span{Length: int64(len(b))}
	type series struct {
		count int
		times []int64
	}
	for _, delay := range []time.Duration{0, 2 * time.Millisecond} {
		rows := []series{{count: 1}, {count: 2}, {count: 4}, {count: 8}}
		for run := range 24 {
			// Rotate the first configuration and discard one warm-up cycle.
			for j := range rows {
				r := &rows[(j+run)%len(rows)]
				reader := &delayedFile{File: f, delay: delay}
				v, e := content.NewSource(reader, "source", c.ViewDescriptor{ID: "view", Read: w}, nil, piece, 0)
				if e != nil {
					t.Fatal(e)
				}
				start := time.Now()
				var m carve.Markers
				e = m.Extend(t.Context(), v, w, len(starts), c.Request{ScanShards: r.count}, d)
				elapsed := time.Since(start)
				if e != nil || len(m.Groups) != 1 || !slices.Equal(m.Groups[0].Headers, starts) || v.ReadBytes() != w.Length || reader.calls.Load() != 16 {
					t.Fatal(e, m, v.ReadBytes(), reader.calls.Load())
				}
				if run >= 4 {
					r.times = append(r.times, elapsed.Nanoseconds())
				}
			}
		}
		for _, r := range rows {
			slices.Sort(r.times)
			t.Logf("FC02a timing %d %d %d %d", delay.Milliseconds(), r.count, len(r.times), (r.times[9]+r.times[10])/2)
		}
	}
}
