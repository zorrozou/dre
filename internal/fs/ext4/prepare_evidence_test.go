package ext4

import (
	"context"
	"os"
	"reflect"
	"sync/atomic"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Count bytes at the view boundary. No version normalization is needed for
// the two ways of opening this exact driver on the same authorized source.
type countedImage struct {
	input *os.File
	read  atomic.Int64
}

func (r *countedImage) ReadAt(buf []byte, at int64) (int, error) {
	n, err := r.input.ReadAt(buf, at)
	r.read.Add(int64(n))
	return n, err
}

func TestBackupReadEquivalence(t *testing.T) {
	name := os.Getenv("DRE_EXT4_PREPARED")
	if name == "" {
		t.Skip("requires remote backup fixture")
	}
	image, err := os.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer image.Close()
	st, err := image.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0222 != 0 {
		t.Fatal(st, err)
	}
	run := func(reuse bool) (f.Probe, []f.Batch, int64) {
		t.Helper()
		r := &countedImage{input: image}
		v, e := f.ReaderView("ext4", "1", r, st.Size(), nil)
		if e != nil {
			t.Fatal(e)
		}
		vol, e := f.NewVolume("backup", "1", []f.Member{{ID: "data", Role: "data", Version: "1", Size: st.Size(), View: v}})
		if e != nil {
			t.Fatal(e)
		}
		driver, e := (Driver{}).SelectMethods([]string{"backup"})
		if e != nil {
			t.Fatal(e)
		}
		var p f.Probe
		var open f.StartScanner
		probeContext, cancel := context.WithCancel(t.Context())
		if reuse {
			p, open, e = driver.(f.PreparedDriver).Prepare(probeContext, vol)
		} else {
			p, e = driver.Probe(probeContext, vol)
			open = func(ctx context.Context) (f.Scanner, error) { return driver.Open(ctx, vol, p) }
		}
		cancel()
		if e != nil || !p.Matched || p.Unsupported != "" || open == nil {
			t.Fatal(e, p)
		}
		scanner, e := open(t.Context())
		if e != nil {
			t.Fatal(e)
		}
		var batches []f.Batch
		var cursor uint64
		count := 0
		for {
			b, e := scanner.Next(t.Context(), cursor, 2)
			if e != nil {
				t.Fatal(e)
			}
			batches = append(batches, b)
			count += len(b.Objects)
			if b.Done {
				break
			}
			if b.Next <= cursor || len(batches) > 4096 {
				t.Fatal("invalid progress", b.Next)
			}
			cursor = b.Next
		}
		if count != 4 {
			t.Fatalf("got %d objects", count)
		}
		return p, batches, r.read.Load()
	}
	ordinary, a, full := run(false)
	prepared, b, fast := run(true)
	if ordinary != prepared || !reflect.DeepEqual(a, b) {
		t.Fatal("opening path changed evidence or metadata")
	}
	if full-fast != st.Size()-1024 {
		t.Fatal(full, fast, st.Size())
	}
	t.Logf("FS08e same driver ordinary=%d prepared=%d saved=%d", full, fast, full-fast)
}
