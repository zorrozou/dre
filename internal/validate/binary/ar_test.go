package binary_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
	bin "github.com/zorrozou/dre/internal/validate/binary"
	"github.com/zorrozou/dre/pkg/filecheck"
)

func arTestMember(label string, b []byte) []byte {
	head := fmt.Appendf(nil, "%-16s%-12d%-6d%-6d%-8s%-10d\x60\n", label, 0, 0, 0, "100644", len(b))
	out := append(head, b...)
	if len(b)%2 == 1 {
		out = append(out, '\n')
	}
	return out
}

func TestArContainment(t *testing.T) {
	inner := append([]byte(bin.ArMagic), arTestMember("inside/", []byte("data"))...)
	current := inner
	starts := []int64{0}
	sizes := []int{len(inner)}
	for i := 0; i < 25; i++ {
		outer := append([]byte(bin.ArMagic), arTestMember("embedded/", append([]byte("123"), current...))...)
		current = append(outer, arTestMember("outside/", []byte("secret sibling"))...)
		sizes = append(sizes, len(current))
		starts = append(starts, starts[len(starts)-1]+71)
	}
	v := archiveView(t, current, 1<<23)
	q := c.Request{MaxRecord: int64(len(current))}
	for i := range starts {
		pass, e := bin.PrepareAr(t.Context(), v, starts, nil, q)
		if e != nil {
			t.Fatal(e)
		}
		for k := i; k < len(starts); k++ {
			r, e := pass(t.Context(), starts[k])
			if e != nil || len(r) != 1 || !r[0].Bounded() || r[0].End-starts[k] != int64(sizes[len(sizes)-1-k]) {
				t.Fatal(i, k, r, e)
			}
		}
	}
	result, e := filecheck.Scan(t.Context(), v, filecheck.Options{Formats: []string{"ar"}})
	if e != nil || len(result.Records) != len(starts) {
		t.Fatal(result, e)
	}
	for i, r := range result.Records {
		if r.Region.Offset != starts[i] || r.Region.Length != int64(sizes[len(sizes)-1-i]) || r.Grade != "structured" {
			t.Fatal(i, r)
		}
	}
	stopped, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := bin.Ar(stopped, v, 0, nil, q); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if _, e := bin.Ar(t.Context(), archiveView(t, current, 8), 0, nil, q); !errors.Is(e, c.ErrBudget) {
		t.Fatal(e)
	}
}

func FuzzArArchive(f *testing.F) {
	for _, p := range [][]byte{
		arTestMember("example/", nil),
		arTestMember("#1/4", []byte("nameabcd")),
		append(arTestMember("//", []byte("example.txt/\n")), arTestMember("/0", []byte("xyz"))...),
		append(arTestMember("/", []byte{0, 0, 0, 1, 0, 0, 0, 78, 'x', 0}), arTestMember("ex/", nil)...),
	} {
		f.Add(p, uint16(4096))
	}
	f.Fuzz(func(t *testing.T, data []byte, n uint16) {
		if len(data) > 16384 {
			return
		}
		p := append([]byte(bin.ArMagic), data...)
		v := archiveView(t, p, 2<<20)
		q := c.Request{MaxRecord: max(int64(n), 1)}
		ms, e := bin.Ar(t.Context(), v, 0, nil, q)
		if e != nil || len(ms) > 1 {
			t.Fatal(ms, e)
		}
		if len(ms) == 0 {
			return
		}
		r, e := ms[0].Region(v.Descriptor().Read, 0, q.MaxRecord)
		if e != nil || r.Length%2 != 0 {
			t.Fatal(ms, e)
		}
		if !ms[0].Bounded() {
			return
		}
		if r.Length < 68 || !bytes.Equal(p[:8], []byte(bin.ArMagic)) {
			t.Fatal(ms)
		}
		q.MaxRecord = r.Length
		next, e := bin.Ar(t.Context(), archiveView(t, p[:r.Length], 2<<20), 0, nil, q)
		if e != nil || len(next) != 1 || next[0] != ms[0] {
			t.Fatal(ms, next, e)
		}
	})
}
