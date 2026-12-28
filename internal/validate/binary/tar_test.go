package binary_test

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	bin "github.com/zorrozou/dre/internal/validate/binary"
	"github.com/zorrozou/dre/pkg/filecheck"
)

func tarSample(t testing.TB, long bool) []byte {
	t.Helper()
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for i := 0; i < 3; i++ {
		name := fmt.Sprintf("dir/name%d", i)
		if long && i == 0 {
			name += strings.Repeat("a", 145)
		}
		if e := w.WriteHeader(&tar.Header{Name: name, Size: 3, Format: tar.FormatPAX}); e != nil {
			t.Fatal(e)
		}
		if _, e := w.Write([]byte("raw")); e != nil {
			t.Fatal(e)
		}
	}
	if e := w.Close(); e != nil {
		t.Fatal(e)
	}
	return b.Bytes()
}

func tarSum(p []byte) {
	copy(p[148:156], "        ")
	sum := 0
	for _, v := range p[:512] {
		sum += int(v)
	}
	copy(p[148:156], fmt.Sprintf("%06o\x00 ", sum))
}

func archiveView(t testing.TB, p []byte, budget int64) content.View {
	t.Helper()
	v, e := content.NewSource(bytes.NewReader(p), "archive", c.ViewDescriptor{ID: "test", Read: c.Span{Length: int64(len(p))}}, nil, 271, budget)
	if e != nil {
		t.Fatal(e)
	}
	return v
}

func TestTarMarkers(t *testing.T) {
	ctx := t.Context()
	a, b := tarSample(t, true), tarSample(t, false)
	data := append(bytes.Clone(a), b...)
	q := c.Request{MaxRecord: int64(len(a))}
	v := archiveView(t, data, 1<<25)
	starts := []int64{0, 1024, 2048, 3072, 5120, 6144, 7168}
	// Initial marker advances on resume, including into a local PAX prefix.
	for i := range starts {
		pass, e := bin.PrepareTar(ctx, v, starts, nil, q)
		if e != nil {
			t.Fatal(e)
		}
		for _, at := range starts[i:] {
			m, e := pass(ctx, at)
			if e != nil {
				t.Fatal(e)
			}
			if at == 0 || at == int64(len(a)) {
				want := int64(len(a))
				if at != 0 {
					want = int64(len(data))
				}
				if len(m) != 1 || m[0].Result != "structured" || m[0].End != want || m[0].Anchor != 257 {
					t.Fatal(at, m)
				}
			} else if len(m) != 0 {
				t.Fatal("duplicate suffix", at, m)
			}
		}
	}
	r, e := filecheck.Scan(ctx, v, filecheck.Options{Formats: []string{"tar"}, MaxRecords: 2})
	if e != nil || len(r.Records) != 2 || r.Markers != 7 || r.Records[0].Anchor != 257 || r.Records[1].Grade != "structured" {
		t.Fatal(r, e)
	}
	if _, e := bin.PrepareTar(ctx, v, []int64{2, 1}, nil, q); !errors.Is(e, c.ErrCorrupt) {
		t.Fatal(e)
	}
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if _, e := bin.PrepareTar(stopped, v, starts, nil, q); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if _, e := bin.Tar(stopped, v, 0, nil, q); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if _, e := bin.Tar(ctx, archiveView(t, a, 517), 0, nil, q); !errors.Is(e, c.ErrBudget) {
		t.Fatal(e)
	}
	for _, test := range []struct {
		name, want string
		mutate     func([]byte)
	}{
		{"bad PAX record", "failed", func(p []byte) { p[512] = '!' }},
		{"limit", "unbounded", func(p []byte) { copy(p[124:136], "00004000000\x00"); tarSum(p) }},
		{"sparse", "unbounded", func(p []byte) { p[156] = tar.TypeGNUSparse; tarSum(p) }},
		{"zero first normal header", "failed", func(p []byte) { clear(p[1024:1536]) }},
		{"lost second header", "prefix", func(p []byte) { p[2050] ^= 1 }},
	} {
		p := bytes.Clone(a)
		test.mutate(p)
		m, e := bin.Tar(ctx, archiveView(t, p, 1<<20), 0, nil, q)
		if e != nil || len(m) != 1 || m[0].Result != test.want {
			t.Fatal(test.name, m, e)
		}
	}
}

func FuzzTarArchive(f *testing.F) {
	f.Add(tarSample(f, false), uint16(4096))
	f.Add(tarSample(f, true), uint16(5120))
	f.Add([]byte("empty"), uint16(0))
	f.Fuzz(func(t *testing.T, p []byte, limit uint16) {
		if len(p) > 16384 {
			return
		}
		if len(p) < 512 {
			p = append(bytes.Clone(p), make([]byte, 512-len(p))...)
		}
		b := bytes.Clone(p)
		copy(b[257:265], "ustar\x0000")
		tarSum(b)
		for _, raw := range [][]byte{p, b} {
			v := archiveView(t, raw, 1<<21)
			q := c.Request{MaxRecord: max(1, int64(limit))}
			m, e := bin.Tar(t.Context(), v, 0, nil, q)
			if e != nil || len(m) > 1 {
				t.Fatal(e, m)
			}
			if len(m) == 0 {
				continue
			}
			region, e := m[0].Region(v.Descriptor().Read, 0, q.MaxRecord)
			if e != nil {
				t.Fatal(m, e)
			}
			if m[0].Bounded() {
				if region.Length < 1536 || region.Length%512 != 0 || !bytes.Equal(raw[region.Length-1024:region.Length], make([]byte, 1024)) {
					t.Fatal(m)
				}
				q.MaxRecord = region.Length - 1
				x, e := bin.Tar(t.Context(), v, 0, nil, q)
				if e != nil || len(x) > 0 && x[0].Bounded() {
					t.Fatal(x, e)
				}
			}
		}
	})
}
