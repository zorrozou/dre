package layout_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	l "github.com/zorrozou/dre/pkg/layout"
)

// Minimal 3-sector guest. Sector 0 is local, 1 inherits, 2 is explicit
// zero. The backing name is deliberately unrelated to the input ID.
func guest() []byte {
	b := make([]byte, 6*512)
	set := func(at int, v uint64) { binary.BigEndian.PutUint64(b[at:], v) }
	put := func(at int, v uint32) { binary.BigEndian.PutUint32(b[at:], v) }
	put(0, 0x514649fb)
	put(4, 3)
	set(8, 136)
	put(16, 6)
	put(20, 9)
	set(24, 1536)
	put(36, 1)
	set(40, 1536)
	set(48, 512)
	put(56, 1)
	put(96, 4)
	put(100, 104)
	put(104, 0xe2792aca)
	put(108, 3)
	copy(b[112:], "raw")
	copy(b[136:], "../bad")
	set(512, 1024)
	for i := 0; i < 6; i++ {
		b[1024+2*i+1] = 1
	}
	set(1536, 1<<63|2048)
	set(2048, 1<<63|2560)
	set(2064, 1)
	for i := 2560; i < len(b); i++ {
		b[i] = 0x42
	}
	return b
}
func TestGuest(t *testing.T) {
	data := guest()
	digest := func(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }
	ctx := t.Context()
	for _, n := range []int{512, 1024, 2048} {
		base := bytes.Repeat([]byte{'a'}, n)
		inputs := map[string]f.View{"child": member(t, "child", data, int64(len(data))), "base": member(t, "base", base, int64(n))}
		configured := l.QCOW2Options{Parents: []l.BackingImage{{ID: "base", SHA256: digest(base), Format: "raw"}}}
		specs := []l.Layer{{ID: "q", Kind: "qcow2", Length: 1536, Inputs: []string{"child", "base"}, QCOW2: &configured}}
		g, e := l.OpenGraph(ctx, inputs, specs, "q")
		if e != nil {
			t.Fatal(e)
		}
		configured.Parents[0].ID = "mutated"
		if g.Layers[0].QCOW2.Parents[0].ID != "base" || len(g.Images) != 1 || len(g.Images[0].Layers) != 2 || g.Images[0].Layers[1].VerifiedSHA256 != digest(base) {
			t.Fatal(g)
		}
		out := make([]byte, 1536)
		copy(out, data[2560:])
		if n >= 1024 {
			copy(out[512:], base[512:1024])
		}
		c, e := l.Trace(ctx, g.Target, f.Span{Offset: 510, Length: 520})
		if e != nil || c.Inherited != 512 || c.Direct+c.KnownZero != 520 || c.Missing != 0 {
			t.Fatal(c, e)
		}
		for from := 0; from < 1536; from += 31 {
			count := min(700, 1536-from)
			b, ok, e := f.Exact(ctx, g.Target, int64(from), int64(count))
			if !ok || e != nil || !bytes.Equal(b, out[from:from+count]) {
				t.Fatal(n, from, e)
			}
		}
		var wg sync.WaitGroup
		for range 16 {
			wg.Go(func() {
				b, ok, e := f.Exact(ctx, g.Target, 0, 1536)
				if e != nil || !ok || !bytes.Equal(out, b) {
					t.Error(e)
				}
			})
		}
		wg.Wait()
		stop, cancel := context.WithCancel(ctx)
		cancel()
		if _, _, e = f.Exact(stop, g.Target, 0, 1); !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
		if _, e = l.OpenGraph(ctx, inputs, specs, "q"); e == nil {
			t.Fatal("changed grant accepted")
		}
	}
}
func FuzzGuest(fz *testing.F) {
	fz.Add([]byte{})
	fz.Add([]byte{8, 0, 1, 4, 4, 1})
	fz.Fuzz(func(t *testing.T, flips []byte) {
		if len(flips) > 128 {
			return
		}
		b := guest()
		for i := 0; i+2 < len(flips); i += 3 {
			at := int(binary.BigEndian.Uint16(flips[i:])) % len(b)
			b[at] ^= flips[i+2]
		}
		in := map[string]f.View{"a": member(t, "a", b, int64(len(b)))}
		spec := []l.Layer{{ID: "q", Kind: "qcow2", Inputs: []string{"a"}, Length: 1536}}
		g, e := l.OpenGraph(t.Context(), in, spec, "q")
		if e != nil {
			return
		}
		c, e := l.Trace(t.Context(), g.Target, f.Span{Length: 1536})
		if e != nil || c.Direct+c.Missing+c.KnownZero != 1536 {
			t.Fatal(c, e)
		}
		if len(flips) == 0 && (c.Direct != 512 || c.KnownZero != 512 || c.Missing != 512) {
			t.Fatal(c)
		}
	})
}
