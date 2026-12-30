package xfs

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// A virtual instrument for Probe, not a recoverable filesystem. It can
// supply only a superblock and its AGF/AGI at each declared position.
// Any linear scan, body read or out-of-bounds access is an error.
type measuredV4 struct {
	groups                            int64
	calls, bytes, primary, unexpected int64
	cancel                            context.CancelFunc
	mutate                            func(int64, []byte)
}

const v4TestStride int64 = 2 << 30

func (r *measuredV4) ReadAt(p []byte, off int64) (int, error) {
	r.calls++
	if off < 0 || off >= r.groups*v4TestStride || len(p) != 512 || off%512 != 0 || off%v4TestStride >= 1536 || r.calls > r.groups*6+16 {
		r.unexpected++
		if r.cancel != nil {
			r.cancel()
		}
		return 0, f.ErrBudget
	}
	r.bytes += int64(len(p))
	clear(p)
	id := uint32(off / v4TestStride)
	const blocks = uint32(v4TestStride / 4096)
	put := be.PutUint32
	switch off % v4TestStride {
	case 0:
		if off == 0 {
			r.primary++
		}
		copy(p, "XFSB")
		put(p[4:], 4096)
		be.PutUint64(p[8:], uint64(r.groups)*uint64(blocks))
		copy(p[32:48], "test-v4-geometry")
		be.PutUint64(p[48:], uint64(blocks)+64)
		be.PutUint64(p[56:], 128)
		put(p[84:], blocks)
		put(p[88:], uint32(r.groups))
		put(p[96:], 16384)
		be.PutUint16(p[100:], 0x3424)
		be.PutUint16(p[102:], 512)
		be.PutUint16(p[104:], 256)
		be.PutUint16(p[106:], 16)
		copy(p[120:], []byte{12, 9, 8, 4, 19})
	case 512:
		copy(p, "XAGF")
		put(p[4:], 1)
		put(p[8:], id)
		put(p[12:], blocks)
		put(p[16:], 1)
		put(p[20:], 2)
		put(p[28:], 1)
		put(p[32:], 1)
	case 1024:
		copy(p, "XAGI")
		put(p[4:], 1)
		put(p[8:], id)
		put(p[12:], blocks)
		put(p[20:], 3)
		put(p[24:], 1)
		for i := 40; i < 296; i += 4 {
			put(p[i:], 0xffffffff)
		}
	}
	if r.mutate != nil {
		r.mutate(off, p)
	}
	return len(p), nil
}

func (r *measuredV4) volume(t testing.TB, extra int64, gaps []f.Span) f.Volume {
	t.Helper()
	size := r.groups*v4TestStride + extra
	view, err := f.ReaderView("data", "v1", r, size, gaps)
	if err != nil {
		t.Fatal(err)
	}
	v, err := f.NewVolume("one", "1", []f.Member{{ID: "data", Role: "data", Version: "v1", Size: size, View: view}})
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func probeV4Driver(t testing.TB) f.Driver {
	t.Helper()
	d, err := (Driver{}).SelectMethods([]string{"v4-primary"})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestV4PrimaryReadBound(t *testing.T) {
	d := probeV4Driver(t)
	for _, groups := range []int64{4, 8192} {
		r := &measuredV4{groups: groups}
		p, err := d.Probe(t.Context(), r.volume(t, 0, nil))
		if err != nil || !p.Matched || p.Unsupported != "" || p.BlockSize != 4096 || !strings.Contains(p.Reason, "declared slots only") || !strings.Contains(p.Reason, "no off-stride search") {
			t.Fatal(groups, p, err)
		}
		if r.unexpected != 0 || r.calls > groups*5+8 || r.bytes != r.calls*512 {
			t.Fatal(groups, r.calls, r.bytes)
		}
		fmt.Println("XF06c.2e probe", groups, groups*v4TestStride, r.calls, r.bytes)
	}
}

func TestV4PrimaryDamage(t *testing.T) {
	d := probeV4Driver(t)
	r := &measuredV4{groups: 4}
	v := r.volume(t, 0, nil)
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := d.Probe(canceled, v); !errors.Is(err, context.Canceled) || r.calls != 0 {
		t.Fatal(err, r.calls)
	}
	check := func(view f.Volume) {
		t.Helper()
		p, err := d.Probe(t.Context(), view)
		if err == nil && p.Matched && (p.Unsupported == "" || p.VolumeID == "") {
			t.Fatal("accepted a damaged declared group", p)
		}
		if r.unexpected != 0 || errors.Is(err, f.ErrBudget) {
			t.Fatal("unexpected full-volume fallback")
		}
	}
	check(r.volume(t, -r.groups*v4TestStride+128, nil))
	check(r.volume(t, 512, nil))
	check(r.volume(t, -512, nil))
	for i := int64(0); i < 4; i++ {
		for _, delta := range []int64{0, 512, 1024} {
			pos := i*v4TestStride + delta
			r = &measuredV4{groups: 4}
			check(r.volume(t, 0, []f.Span{{Offset: pos, Length: 1}}))
			r = &measuredV4{groups: 4, mutate: func(off int64, p []byte) {
				if off == pos {
					if delta == 0 {
						p[32] ^= 1
					} else {
						p[11] ^= 1
					}
				}
			}}
			check(r.volume(t, 0, nil))
		}
	}
	// A change to even a non-layout byte between the origin check and
	// the survey, or later at Open, must invalidate the saved proof.
	r = &measuredV4{groups: 4}
	r.mutate = func(off int64, p []byte) {
		if off == 0 && r.primary >= 2 {
			p[116] ^= 1
		}
	}
	check(r.volume(t, 0, nil))
	r = &measuredV4{groups: 4}
	view := r.volume(t, 0, nil)
	p, start, err := d.(f.PreparedDriver).Prepare(t.Context(), view)
	if err != nil || p.Unsupported != "" || start == nil {
		t.Fatal(p, err)
	}
	r.mutate = func(off int64, p []byte) {
		if off == 0 {
			p[116] ^= 1
		}
	}
	r.calls = 0
	sc, err := start(t.Context())
	if sc != nil || !errors.Is(err, f.ErrCorrupt) {
		t.Fatal("changed primary reused", err)
	}
	// The traditional survey still searches beyond declared slots.
	ordinary, err := (Driver{}).SelectMethods([]string{"v4"})
	if err != nil {
		t.Fatal(err)
	}
	r = &measuredV4{groups: 4}
	survey, stop := context.WithCancel(t.Context())
	defer stop()
	r.cancel = stop
	if p, e := ordinary.Probe(survey, r.volume(t, 0, nil)); r.unexpected == 0 || p.Matched && p.Unsupported == "" {
		t.Fatal("expected a non-slot read", p, e)
	}
}

func BenchmarkV4PrimaryProbe(b *testing.B) {
	d := probeV4Driver(b)
	r := &measuredV4{groups: 8192}
	view := r.volume(b, 0, nil)
	b.ReportAllocs()
	for b.Loop() {
		r.calls, r.bytes = 0, 0
		p, err := d.Probe(b.Context(), view)
		if err != nil || !p.Matched || p.Unsupported != "" {
			b.Fatal(p, err)
		}
	}
	b.ReportMetric(float64(r.bytes), "bytes-read/op")
}
