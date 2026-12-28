package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/export"
	"github.com/zorrozou/dre/internal/job"
)

type orderedSource struct {
	content.View
	id      int
	entered chan<- int
	release <-chan struct{}
	done    chan<- int
	calls   *atomic.Int32
}

func (v orderedSource) Read(ctx context.Context, w c.Span, emit func(content.Piece) error) error {
	v.calls.Add(1)
	select {
	case v.entered <- v.id:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case <-v.release:
	case <-ctx.Done():
		return ctx.Err()
	}
	if e := v.View.Read(ctx, w, emit); e != nil {
		return e
	}
	select {
	case v.done <- v.id:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func batchParts(t *testing.T, n int) (*os.Root, []export.Part, *content.Source) {
	t.Helper()
	dir, e := os.OpenRoot(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { dir.Close() })
	var raw []byte
	var parts []export.Part
	for i := range n {
		a := bytes.Repeat([]byte{byte(i + 1)}, 8192+i)
		id := fmt.Sprintf("item-%02d", i)
		parts = append(parts, export.Part{ID: id, Name: id + ".bin", Logical: c.Span{Length: int64(len(a))}, Source: c.Span{Offset: int64(len(raw)), Length: int64(len(a))}})
		raw = append(raw, a...)
	}
	src, e := content.NewSource(bytes.NewReader(raw), "source", c.ViewDescriptor{ID: "test", Read: c.Span{Length: int64(len(raw))}}, nil, 137, 0)
	if e != nil {
		t.Fatal(e)
	}
	for i := range parts {
		parts[i].View = src
	}
	return dir, parts, src
}

func TestBatchConcurrentReadersAndOrder(t *testing.T) {
	const n = 4
	dir, parts, src := batchParts(t, n)
	entered, done := make(chan int, n), make(chan int)
	var gates [n]chan struct{}
	var calls atomic.Int32
	for i := range parts {
		gates[i] = make(chan struct{})
		parts[i].View = orderedSource{src, i, entered, gates[i], done, &calls}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	var reserved []job.Pending
	var started int
	finished := make(chan error, 1)
	var ready []job.Pending
	go func() {
		var e error
		ready, e = fillBatch(ctx, dir, parts, func(a job.Pending) error {
			if calls.Load() != 0 {
				return errors.New("worker read before reservation barrier")
			}
			reserved = append(reserved, a)
			return nil
		}, func() error { started++; return nil })
		finished <- e
	}()
	seen := map[int]bool{}
	for range n {
		select {
		case i := <-entered:
			seen[i] = true
		case e := <-finished:
			t.Fatal("batch finished early", e)
		case <-ctx.Done():
			t.Fatal("expected overlapping source reads")
		}
	}
	if len(seen) != n {
		t.Fatal(seen)
	}
	for i := n - 1; i >= 0; i-- {
		close(gates[i])
		select {
		case v := <-done:
			if v != i {
				t.Fatal(v, i)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if e := <-finished; e != nil {
		t.Fatal(e)
	}
	if len(ready) != n || len(reserved) != n || started != n || src.ReadBytes() != src.Descriptor().Read.Length {
		t.Fatal(ready, reserved, started, src.ReadBytes())
	}
	for i, r := range ready {
		p := parts[i]
		if reserved[i].Object != r.Object || reserved[i].Temp != r.Temp || !matches(p, r.Receipt) || r.Receipt.Verified {
			t.Fatal(i, r)
		}
		if _, e := dir.Lstat(p.Name); !os.IsNotExist(e) {
			t.Fatal("worker published", e)
		}
		got, e := dir.ReadFile(r.Temp)
		if e != nil || !bytes.Equal(got, bytes.Repeat([]byte{byte(i + 1)}, 8192+i)) {
			t.Fatal(i, e)
		}
	}
}

func TestBatchFailureJoinsReaders(t *testing.T) {
	stop := errors.New("test interruption")
	for _, step := range []string{"before", "reserve", "occupied", "write"} {
		t.Run(step, func(t *testing.T) {
			dir, p, src := batchParts(t, 8)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if step == "before" {
				cancel()
			}
			if step == "occupied" {
				if e := dir.WriteFile(p[5].Name, []byte("prior"), 0600); e != nil {
					t.Fatal(e)
				}
			}
			n := 0
			out, e := fillBatch(ctx, dir, p, func(a job.Pending) error {
				n++
				if n == 5 && step == "reserve" {
					return stop
				}
				return nil
			}, func() error { return stop })
			if e == nil || len(out) != 0 {
				t.Fatal(e, out)
			}
			if step == "before" && !errors.Is(e, context.Canceled) || step != "before" && step != "occupied" && !errors.Is(e, stop) {
				t.Fatal(e)
			}
			if step != "write" && src.ReadBytes() != 0 {
				t.Fatal("early source read")
			}
			files, e := fs.ReadDir(dir.FS(), ".")
			if e != nil {
				t.Fatal(e)
			}
			if step == "occupied" {
				b, e := dir.ReadFile(p[5].Name)
				if e != nil || len(files) != 1 || string(b) != "prior" {
					t.Fatal(e, files)
				}
			} else if len(files) != 0 {
				t.Fatal(files)
			}
		})
	}
}
func FuzzBatchWidth(t *testing.F) {
	t.Add(uint8(4), uint16(5), uint16(2), []byte{1, 2, 3})
	t.Add(uint8(1), uint16(0), uint16(0), []byte{0, 0, 0})
	t.Fuzz(func(t *testing.T, jobs uint8, total, used uint16, data []byte) {
		if len(data) > 96 {
			return
		}
		q := c.Request{Jobs: int(jobs % 33), Budget: c.Budget{WriteBytes: int64(total)}}
		work := make([]export.Part, len(data))
		want := 0
		available := int64(total) - int64(used)
		for i, b := range data {
			work[i].Logical.Length = int64(b)
			if i == want && i < q.Jobs && (total == 0 || available >= int64(b)) {
				want++
				available -= int64(b)
			}
		}
		got := batchWidth(q, int64(used), work)
		if (want >= 2 || got >= 2) && want != got {
			t.Fatal(want, got)
		}
		q.Budget.ReadBytes = 1
		if batchWidth(q, 0, work) > 1 {
			t.Fatal("unordered finite reads")
		}
	})
}

// Optional controlled staging test. Count bytes, compare inputs and
// remove private temporaries outside each timed region. This excludes
// the job store, source discovery and all publication.
func TestBatchTiming(t *testing.T) {
	if os.Getenv("DRE_BATCH_TIMING") != "1" || os.Getenv("DRE_REMOTE_LAB") != "1" {
		t.Skip("optional lab measurement")
	}
	const n, size = 16, 2 << 20
	raw := make([]byte, n*size)
	for i := range raw {
		raw[i] = byte(i/size + 1)
	}
	dir, e := os.OpenRoot(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer dir.Close()
	zero := func() error { return nil }
	slots := make([]export.Part, n)
	for i := range slots {
		id := fmt.Sprintf("item-%02d", i)
		slots[i] = export.Part{ID: id, Name: id + ".bin", Logical: c.Span{Length: size}, Source: c.Span{Offset: int64(i) * size, Length: size}}
	}
	for round := range 6 {
		order := []int{1, 4, 8}
		if round%2 == 1 {
			order = []int{8, 4, 1}
		}
		for _, width := range order {
			src, err := content.NewSource(bytes.NewReader(raw), "memory", c.ViewDescriptor{ID: "test", Read: c.Span{Length: int64(len(raw))}}, nil, 128<<10, 0)
			if err != nil {
				t.Fatal(err)
			}
			for i := range slots {
				slots[i].View = src
			}
			var made []job.Pending
			start := time.Now()
			for i := 0; i < n; i += width {
				if width == 1 {
					item, e := export.Stage(t.Context(), dir, src, slots[i], func(job.Stage) error { return nil }, zero)
					if e != nil {
						t.Fatal(e)
					}
					made = append(made, *item)
				} else {
					batch, e := fillBatch(t.Context(), dir, slots[i:i+width], func(job.Pending) error { return nil }, zero)
					if e != nil {
						t.Fatal(e)
					}
					made = append(made, batch...)
				}
			}
			elapsed := time.Since(start)
			if src.ReadBytes() != int64(len(raw)) || len(made) != n {
				t.Fatal("meter")
			}
			for i, v := range made {
				got, e := dir.ReadFile(v.Temp)
				if e != nil || !matches(slots[i], v.Receipt) || !bytes.Equal(got, raw[i*size:(i+1)*size]) {
					t.Fatal("stage", i, e)
				}
				if e = export.Verify(t.Context(), dir, v.Temp, v.Receipt); e != nil {
					t.Fatal(e)
				}
				if e = export.Discard(dir, slots[i], job.Stage{Temp: v.Temp, Object: v.Object, Candidate: v.Receipt.CandidateID, File: v.Receipt.File}); e != nil {
					t.Fatal(e)
				}
			}
			t.Logf("staging %d %d %.2f", round, width, float64(elapsed)/1e6)
		}
	}
}
