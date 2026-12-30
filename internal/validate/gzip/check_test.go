package gzip_test

import (
	"bytes"
	std "compress/gzip"
	"context"
	"errors"
	"testing"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate/gzip"
)

func member(t *testing.T, data []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	w := std.NewWriter(&b)
	w.Name = "../untrusted"
	w.Comment = "comment"
	w.Extra = []byte{0, 1, 2, 3}
	if _, e := w.Write(data); e != nil {
		t.Fatal(e)
	}
	if e := w.Close(); e != nil {
		t.Fatal(e)
	}
	return b.Bytes()
}
func TestMember(t *testing.T) {
	raw := bytes.Repeat([]byte{42, 0, 99, 12, 255}, 2000)
	body := member(t, raw)
	next := member(t, nil)
	off := int64(4095)
	for _, tc := range []string{"ok", "next", "zero", "empty", "badflags", "CRC", "length", "truncated", "short-flags", "gap", "gap-after", "limit", "expanded", "ctx", "budget"} {
		t.Run(tc, func(t *testing.T) {
			for _, chunk := range []int64{1, 3, 257, 4096, 65536} {
				data := bytes.Clone(body)
				var gaps []c.Span
				var budget int64
				result := "passed"
				limit, expanded := int64(1<<20), int64(len(raw))
				switch tc {
				case "next":
					data = append(data, next...)
				case "zero":
					data = append(data, make([]byte, 4096)...)
				case "empty":
					data = next
				case "badflags":
					data[3] |= 0x80
					result = "failed"
				case "CRC":
					data[len(data)-8] ^= 1
					result = "failed"
				case "length":
					data[len(data)-1] ^= 1
					result = "failed"
				case "truncated":
					data = data[:len(data)-1]
					result = "unbounded"
				case "short-flags":
					data = data[:3]
					result = "unbounded"
				case "gap":
					gaps = []c.Span{{Offset: off + int64(len(body)) - 10, Length: 5}}
					result = "unbounded"
				case "gap-after":
					gaps = []c.Span{{Offset: off + int64(len(body)), Length: 1}}
					data = append(data, 0)
				case "limit":
					limit = int64(len(body)) - 1
					result = "unbounded"
				case "expanded":
					expanded--
					result = "unbounded"
				case "budget":
					budget = 18
				}
				blob := append(make([]byte, off), data...)
				s, e := content.NewSource(bytes.NewReader(blob), "src", c.ViewDescriptor{ID: "a", Read: c.Span{Offset: off, Length: int64(len(data))}}, gaps, chunk, budget)
				if e != nil {
					t.Fatal(e)
				}
				ctx, cancel := context.WithCancel(context.Background())
				if tc == "ctx" {
					cancel()
				}
				a, e := gzip.Check(ctx, s, off, limit, expanded)
				cancel()
				if tc == "ctx" {
					if !errors.Is(e, context.Canceled) {
						t.Fatal(e)
					}
					continue
				}
				if tc == "budget" {
					if !errors.Is(e, c.ErrBudget) {
						t.Fatal(e)
					}
					continue
				}
				if e != nil || len(a) != 1 || a[0].Result != result {
					t.Fatalf("chunk %d, %v %v", chunk, a, e)
				}
				if result == "passed" {
					n := len(body)
					if tc == "empty" {
						n = len(next)
					}
					if a[0].End != off+int64(n) {
						t.Fatal(a)
					}
				}
			}
		})
	}
}
func TestNonContiguousMember(t *testing.T) {
	data := member(t, []byte("original"))
	n := int64(len(data))
	mid := n / 2
	raw := append(bytes.Clone(data[mid:]), data[:mid]...)
	d := c.ViewDescriptor{ID: "origin", Read: c.Span{Length: n}}
	s, _ := content.NewSource(bytes.NewReader(raw), "o", d, nil, 3, 0)
	d.ID = "logical"
	m, e := content.NewMapped(d, []content.Segment{
		{Logical: c.Span{Length: mid}, State: c.Data, Physical: n - mid, Parent: s},
		{Logical: c.Span{Offset: mid, Length: n - mid}, State: c.Data, Parent: s}})
	if e != nil {
		t.Fatal(e)
	}
	a, e := gzip.Check(context.Background(), m, 0, 1024, 16)
	if e != nil || len(a) != 1 || a[0].End != n || a[0].Result != "passed" {
		t.Fatal(a, e)
	}
}

func TestMemberCombinedLimits(t *testing.T) {
	raw := bytes.Repeat([]byte{1, 2, 3, 4}, 20000)
	body := member(t, raw)
	run := func(data []byte, left *int64, expanded int64, want string, wantErr error) {
		t.Helper()
		d := c.ViewDescriptor{ID: "m", Read: c.Span{Length: int64(len(data))}}
		s, e := content.NewSource(bytes.NewReader(data), "member", d, nil, 37, 0)
		if e != nil {
			t.Fatal(e)
		}
		got, e := gzip.CheckWithBudget(t.Context(), s, 0, int64(len(data)), expanded, left)
		if !errors.Is(e, wantErr) || wantErr == nil && (len(got) != 1 || got[0].Result != want) || wantErr != nil && len(got) != 0 {
			t.Fatal(got, e, want, wantErr)
		}
	}
	n := int64(len(raw))
	left := 2 * n
	run(append(bytes.Clone(body), body...), &left, n, "passed", nil)
	if left != n {
		t.Fatal("charged another member", left)
	}
	run(body, &left, n, "passed", nil)
	if left != 0 {
		t.Fatal(left)
	}
	run(member(t, nil), &left, 1, "passed", nil)
	run(body, &left, n, "", c.ErrBudget)
	left = n - 1
	run(body, &left, n, "", c.ErrBudget)
	if left != 0 {
		t.Fatal(left)
	}
	left = n
	run(body, &left, 100, "unbounded", nil)
	if left != n-101 {
		t.Fatal(left)
	}
	left = n
	damaged := bytes.Clone(body)
	damaged[len(damaged)-8] ^= 1
	run(damaged, &left, n, "failed", nil)
	if left != 0 {
		t.Fatal("uncharged bad checksum", left)
	}
	left = n
	run(body[:len(body)-3], &left, n, "unbounded", nil)
	if left != 0 {
		t.Fatal("uncharged truncated prefix", left)
	}
	left = -1
	run(body, &left, n, "", c.ErrRange)
}
