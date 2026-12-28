package gzip_test

import (
	"bytes"
	std "compress/gzip"
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
	"github.com/zorrozou/dre/internal/validate/gzip"
)

// Force ordinary streaming, as for translated or reconstructed views.
type wrapped struct{ content.View }

func stored(t *testing.T, n int) []byte {
	t.Helper()
	size := n - 28
	for i := 0; i < 4; i++ {
		var b bytes.Buffer
		w, e := std.NewWriterLevel(&b, std.NoCompression)
		if e != nil {
			t.Fatal(e)
		}
		body := make([]byte, size)
		for j := range body {
			body[j] = byte(j*31 + j/7)
		}
		if _, e = w.Write(body); e != nil {
			t.Fatal(e)
		}
		if e = w.Close(); e != nil {
			t.Fatal(e)
		}
		if b.Len() == n {
			return b.Bytes()
		}
		size += n - b.Len()
	}
	t.Fatal("member size", n)
	return nil
}

func TestProbeSeams(t *testing.T) {
	const off = 37
	lengths := []int{127, 128, 129, 1023, 1024, 1025, 8191, 8192, 8193, 32767, 32768, 32769, 65535, 65536, 65537, 1<<20 + 317}
	for _, n := range lengths {
		data := append(make([]byte, off), stored(t, n)...)
		data = append(data, member(t, []byte("next"))...)
		data = append(data, make([]byte, 1<<16)...)
		for _, kind := range []string{"full", "missing last", "missing next", "bad CRC", "cut", "exact", "short budget", "expanded"} {
			var gaps []c.Span
			limit := int64(len(data) - off)
			expanded := int64(n)
			want := "passed"
			var budget int64
			input := data
			switch kind {
			case "missing last":
				gaps = []c.Span{{Offset: off + int64(n) - 1, Length: 1}}
				want = "unbounded"
			case "missing next":
				gaps = []c.Span{{Offset: off + int64(n), Length: 1}}
			case "bad CRC":
				input = bytes.Clone(data)
				input[off+n-8] ^= 8
				want = "failed"
			case "cut":
				limit = int64(n - 1)
				want = "unbounded"
			case "exact":
				budget = int64(n + 4)
			case "short budget":
				budget = int64(n + 3)
			case "expanded":
				expanded = 16
				want = "unbounded"
			}
			run := func(fixed bool) ([]validate.Match, int64, error) {
				d := c.ViewDescriptor{ID: "logical", Read: c.Span{Offset: off, Length: int64(len(data) - off)}}
				s, e := content.NewSource(bytes.NewReader(input), "test", d, gaps, 1<<16, budget)
				if e != nil {
					t.Fatal(e)
				}
				var v content.View = s
				if fixed {
					v = wrapped{s}
				}
				m, e := gzip.Check(context.Background(), v, off, limit, expanded)
				return m, s.ReadBytes(), e
			}
			old, prior, e1 := run(true)
			got, used, e2 := run(false)
			if used > prior || budget > 0 && used != budget || !reflect.DeepEqual(old, got) || !errors.Is(e1, e2) {
				t.Fatalf("n=%d kind=%s fixed %v %d %v adaptive %v %d %v", n, kind, old, prior, e1, got, used, e2)
			}
			if kind == "short budget" {
				if !errors.Is(e2, c.ErrBudget) {
					t.Fatal(n, kind, e2)
				}
				continue
			}
			if e2 != nil || len(got) != 1 || got[0].Result != want || want == "passed" && got[0].End != off+int64(n) {
				t.Fatal(n, kind, got, e2)
			}
			if kind == "full" {
				floor := int64((n + 32767) / 32768 * 32768)
				expected := floor
				for _, high := range []int64{128, 1024, 8192} {
					if int64(n) <= high {
						expected = high
						break
					}
				}
				if prior != floor+4 || used != expected+4 {
					t.Fatal(n, used, prior)
				}
			}
		}
	}
}
