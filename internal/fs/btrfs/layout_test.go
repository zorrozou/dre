package btrfs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"hash/crc32"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	b "github.com/zorrozou/dre/pkg/btree"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

type edits struct {
	r       io.ReaderAt
	patches map[int64][]byte
}

func (p edits) ReadAt(buf []byte, at int64) (int, error) {
	n, err := p.r.ReadAt(buf, at)
	for start, replacement := range p.patches {
		low, high := max(start, at), min(start+int64(len(replacement)), at+int64(n))
		if low < high {
			copy(buf[low-at:high-at], replacement[low-start:high-start])
		}
	}
	return n, err
}
func patch(t *testing.T, r io.ReaderAt, at, size int64, fix func([]byte)) io.ReaderAt {
	t.Helper()
	a := make([]byte, size)
	if _, err := r.ReadAt(a, at); err != nil {
		t.Fatal(err)
	}
	fix(a)
	return edits{r, map[int64][]byte{at: a}}
}
func seal(a []byte) { le.PutUint32(a, crc32.Checksum(a[32:], castagnoli)) }
func fixture(t *testing.T, name string) *os.File {
	t.Helper()
	dir := os.Getenv("DRE_BTRFS_FIXTURE")
	if dir == "" {
		t.Skip("requires offline mkfs.btrfs fixture")
	}
	file, err := os.Open(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { file.Close() })
	return file
}
func volume(t *testing.T, readers ...io.ReaderAt) f.Volume {
	t.Helper()
	var slots []f.Member
	for i, r := range readers {
		m := f.Member{ID: string(rune('a' + i)), Role: "btrfs", Size: 192 << 20, Version: "1"}
		if i == 0 {
			m.ID, m.Role = "data", "data"
		}
		if r != nil {
			v, e := f.ReaderView(m.ID, "1", r, m.Size, nil)
			if e != nil {
				t.Fatal(e)
			}
			m.View = v
		}
		slots = append(slots, m)
	}
	v, e := f.NewVolume("test", "1", slots)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func openTest(t *testing.T, readers ...io.ReaderAt) *disk {
	t.Helper()
	d, p, e := probe(t.Context(), volume(t, readers...))
	if e != nil || !p.Matched || p.Unsupported != "" || d == nil {
		t.Fatalf("probe %+v %v", p, e)
	}
	return d
}

func TestOfflineSubvolumes(t *testing.T) {
	ctx := t.Context()
	file := fixture(t, "volume.img")
	d := openTest(t, file)
	if e := d.layout(ctx); e != nil {
		t.Fatal(e)
	}
	if d.roots[5].dir != 256 || d.roots[7].gen == 0 || !d.roots[256].readonly || d.refs[[2]uint64{5, 256}].name != "older" || len(d.issues) != 0 {
		t.Fatalf("unexpected roots %+v, links %+v, issues %+v", d.roots, d.refs, d.issues)
	}
	var count int
	for _, id := range []uint64{5, 7, 256} {
		if err := d.walk(ctx, id, d.roots[id].edge, func(k key, x item) error { count++; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("generation=%d chunks=%d trees=%d items=%d", d.gen, len(d.sections), len(d.roots), count)
	if count < 30 {
		t.Fatal(count)
	}
	// A valid but older primary must not beat a more recent backup.
	if d.gen <= 1 {
		t.Fatal("fixture lacks an earlier generation")
	}
	for _, at := range []int64{mainSuper, 64 << 20} {
		stale := patch(t, file, at, superBytes, func(a []byte) {
			le.PutUint64(a[72:], d.gen-1)
			le.PutUint64(a[164:], min(d.gen-1, d.chunkGen))
			le.PutUint64(a[80:], uint64(d.root+d.node))
			seal(a)
		})
		got := openTest(t, stale)
		if got.gen != d.gen || got.root != d.root || got.layout(ctx) != nil || len(got.issues) != map[bool]int{true: 1, false: 0}[at == mainSuper] {
			t.Fatal(got.gen, got.root, got.issues)
		}
	}
	corrupt := func(a []byte) { a[0] ^= 255 }
	for _, at := range []int64{mainSuper, 64 << 20} {
		h := openTest(t, patch(t, file, at, superBytes, corrupt))
		if err := h.layout(ctx); err != nil || len(h.issues) != map[bool]int{true: 1, false: 0}[at == mainSuper] {
			t.Fatal(err, h.issues)
		}
	}
	both := patch(t, patch(t, file, mainSuper, superBytes, corrupt), 64<<20, superBytes, corrupt)
	if _, p, err := probe(ctx, volume(t, both)); err != nil || p.Matched {
		t.Fatal(p, err)
	}
	conflict := patch(t, file, mainSuper, superBytes, func(a []byte) { le.PutUint64(a[80:], uint64(d.root+d.node)); seal(a) })
	if _, p, e := probe(ctx, volume(t, conflict)); e != nil || !p.Matched || p.Unsupported == "" {
		t.Fatal(p, e)
	}
	for _, where := range []struct {
		addr int64
		kind uint64
	}{{d.root, metadata}, {d.chunks, system}} {
		r, err := d.locations(ctx, f.Span{Offset: where.addr, Length: d.node}, where.kind)
		if err != nil || len(r) != 2 {
			t.Fatal(r, err)
		}
		for idx, damaged := range []func([]byte){corrupt, func(a []byte) { le.PutUint64(a[80:], u64(a, 80)-1); seal(a) }, func(a []byte) { le.PutUint64(a[48:], u64(a, 48)+4096); seal(a) }} {
			want := []string{"tree checksum mismatch", "wrong tree generation", "wrong logical tree address"}[idx]
			one := patch(t, file, r[0].Physical, d.node, damaged)
			h := openTest(t, one)
			if err := h.layout(ctx); err != nil || len(h.issues) != 1 || h.issues[0].Result != "selected" || !strings.Contains(h.issues[0].Reason, "copy 1 data byte") || !strings.Contains(h.issues[0].Reason, "rejected "+want) {
				t.Fatal(err, h.issues)
			}
			none := openTest(t, patch(t, one, r[1].Physical, d.node, damaged))
			if e := none.layout(ctx); !errors.Is(e, b.ErrUnavailable) {
				t.Fatal(e)
			}
		}
		different := patch(t, file, r[0].Physical, d.node, func(a []byte) { a[2048] ^= 1; seal(a) })
		clash := openTest(t, different)
		if err := clash.layout(ctx); !errors.Is(err, bad) || len(clash.issues) != 1 || clash.issues[0].Result != "conflict" || strings.Count(clash.issues[0].Reason, "checked") != 2 {
			t.Fatalf("two conflicting copies accepted %v", err)
		}
	}
}

func TestOfflineMulti(t *testing.T) {
	east, west := fixture(t, "east"), fixture(t, "west")
	ctx := t.Context()
	for _, set := range [][]io.ReaderAt{{east, west}, {west, east}, {east}, {west, nil}} {
		d := openTest(t, set...)
		if err := d.layout(ctx); err != nil {
			t.Fatal(err)
		}
		if d.devices != 2 || d.roots[5].dir != 256 || len(d.members) == 1 && len(d.issues) == 0 {
			t.Fatal(d.devices, d.issues)
		}
	}
	older := patch(t, west, mainSuper, superBytes, func(a []byte) { le.PutUint64(a[72:], u64(a, 72)+1); seal(a) })
	for _, other := range []io.ReaderAt{east, older, fixture(t, "volume.img"), bytes.NewReader(make([]byte, 0))} {
		if _, p, e := probe(ctx, volume(t, east, other)); e == nil && p.Unsupported == "" {
			t.Fatal("accepted mismatched member", p)
		}
	}
}

func TestLayoutBoundaries(t *testing.T) {
	for _, tc := range []struct {
		flags          uint64
		n, sub, copies int
	}{{0, 1, 0, 1}, {dup, 2, 1, 2}, {raid1, 2, 0, 2}, {raid10, 4, 2, 2}, {raid10, 2, 2, 2}, {raid10, 2, 1, 0}, {raid0, 1, 1, 1}, {raid0, 5, 1, 1}, {raid1c3, 3, 0, 3}, {raid1c4, 4, 0, 4}, {raid10, 3, 2, 0}, {raid1, 3, 1, 0}, {raid0, 0, 0, 0}, {dup, 1, 0, 0}, {128, 2, 0, 0}} {
		n, e := geometry(tc.flags, tc.n, tc.sub)
		if n != tc.copies || (e == nil) != (n != 0) {
			t.Fatal(tc, n, e)
		}
	}
	a, z := key{1, 255, math.MaxUint64}, key{2, 0, 0}
	if compare(a, z) >= 0 || compare(z, a) <= 0 || compare(z, z) != 0 {
		t.Fatal("invalid ordering")
	}
	field := le.AppendUint64(nil, 0x8cb841db40e6ae83)
	if checksumSize(1) != 8 || !matches(1, field, []byte("123456789")) || matches(1, field[:7], []byte("123456789")) || matches(1, field, []byte("123456788")) || matches(0, field, []byte("123456789")) {
		t.Fatal("XXH64 width, value or selector")
	}
	sum := sha256.Sum256([]byte("image"))
	if !matches(2, sum[:], []byte("image")) || matches(2, sum[:], []byte("other")) || matches(3, sum[:], nil) {
		t.Fatal("checksum selection")
	}
	d := disk{format: format{sector: 4096, node: 16384, gen: 2}}
	p := make([]byte, 16384)
	le.PutUint32(p[96:], math.MaxUint32)
	if _, e := d.decode(p, f.Run{}, edge{}); e == nil {
		t.Fatal("item count")
	}
	le.PutUint32(p[96:], 1)
	for _, offset := range []uint32{0, 1, math.MaxUint32, 16384 - header - 2} {
		le.PutUint32(p[header+17:], offset)
		le.PutUint32(p[header+21:], 1)
		if _, e := d.decode(p, f.Run{}, edge{}); e == nil {
			t.Fatal(offset)
		}
	}
	le.PutUint32(p[header+17:], 16384-header-1)
	if _, e := d.decode(p, f.Run{}, edge{}); e != nil {
		t.Fatal(e)
	}
	if _, e := d.decode(p, f.Run{}, edge{child: true, first: z}); e == nil {
		t.Fatal("unbound child")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := d.loadRoots(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
