package ext4

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func choicesFor(t *testing.T, n int, want string) (*extentSearch, *f.Object) {
	t.Helper()
	raw := append(bytes.Repeat([]byte{'a'}, n), bytes.Repeat([]byte{'b'}, n)...)
	v, e := f.ReaderView("data", "1", bytes.NewReader(raw), int64(len(raw)), nil)
	if e != nil {
		t.Fatal(e)
	}
	vol, e := f.NewVolume("volume", "1", []f.Member{{ID: "data", Role: "data", Size: int64(len(raw)), Version: "1", View: v}})
	if e != nil {
		t.Fatal(e)
	}
	target := f.ExpectedFile{Object: "2", Generation: "3", Size: int64(n), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(want)))}
	obj := &f.Object{Key: f.Key{Volume: "volume", Object: target.Object, Generation: target.Generation}, Status: f.Historical, RequireDigest: true, Size: target.Size, Unresolved: "unchecked"}
	x := &extentSearch{vol: vol, want: target, logged: n, differences: n}
	for i := range n {
		current := f.Run{Span: f.Span{Offset: int64(i), Length: 1}, Physical: int64(i), State: f.Data, Member: "data"}
		prior := current
		prior.Physical += int64(n)
		if e := x.add(extentChoice{base: current, log: []f.Run{prior}, different: i + 1, later: i%2 == 0}); e != nil {
			t.Fatal(e)
		}
	}
	return x, obj
}

func TestBoundedExtentChoices(t *testing.T) {
	for _, tc := range []struct {
		target, why string
		attempts    int
		limited     bool
	}{
		{"bbb", "prefer verified", 1, false},
		{"bab", "replace post-deletion", 2, false},
		{"baa", "mixed block", 3, false},
		{"aba", "mixed block", 4, false},
		{"ccc", "no trusted", 7, false},
		{"babababab", "replace post-deletion", 2, false},
		{"bbabababa", "no trusted", 2, true},
		{"cccccccc", "no trusted", 255, false},
	} {
		t.Run(tc.target, func(t *testing.T) {
			x, o := choicesFor(t, len(tc.target), tc.target)
			if e := x.search(t.Context(), o); e != nil {
				t.Fatal(e)
			}
			if x.attempts != tc.attempts || x.limited != tc.limited || len(o.Evidence) != 1 || !strings.HasPrefix(o.Evidence[0].Reason, tc.why) {
				t.Fatal(*o, x.attempts, x.limited)
			}
			if tc.why == "no trusted" {
				if o.Unresolved == "" || len(o.Runs) > 0 {
					t.Fatal(*o)
				}
				return
			}
			v, e := x.vol.MapObject("test", *o)
			if e != nil || o.Unresolved != "" {
				t.Fatal(*o, e)
			}
			got, ok, e := f.Exact(t.Context(), v, 0, o.Size)
			if e != nil || !ok || string(got) != tc.target {
				t.Fatal(string(got), e)
			}
		})
	}
}

func TestAlternativeWorkLimit(t *testing.T) {
	for _, extra := range []int64{maxAlternativeBytes - 3, maxAlternativeBytes - 2, maxAlternativeBytes} {
		x, o := choicesFor(t, 3, "bab")
		x.extra = extra
		if e := x.search(t.Context(), o); e != nil {
			t.Fatal(e)
		}
		ok := extra+3 <= maxAlternativeBytes
		if ok == x.limited || ok != (o.Unresolved == "") || x.extra > maxAlternativeBytes {
			t.Fatal(x, o)
		}
	}
	x, o := choicesFor(t, 4, "abba")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if e := x.search(ctx, o); !errors.Is(e, context.Canceled) || x.attempts != 0 || o.Unresolved == "" {
		t.Fatal(e, x, o)
	}
}

func FuzzExtentChoices(fz *testing.F) {
	fz.Add(uint8(3), uint8(2), uint8(4), uint8(0))
	fz.Add(uint8(4), uint8(6), uint8(6), uint8(1))
	fz.Add(uint8(1), uint8(1), uint8(1), uint8(2))
	fz.Fuzz(func(t *testing.T, count, mask, after, limit uint8) {
		n := int(count%5) + 1
		mask &= 1<<n - 1
		if mask == 0 {
			mask = 1
		}
		body := bytes.Repeat([]byte{'a'}, n)
		for i := range n {
			if mask&(1<<i) != 0 {
				body[i] = 'b'
			}
		}
		x, o := choicesFor(t, n, string(body))
		for i := range x.choices {
			x.choices[i].later = after&(1<<i) != 0
		}
		if limit&1 == 1 {
			x.extra = maxAlternativeBytes - int64(limit)
		}
		if e := x.search(t.Context(), o); e != nil {
			t.Fatal(e)
		}
		if x.extra > maxAlternativeBytes || x.attempts >= 1<<n {
			t.Fatal(x)
		}
		if o.Unresolved != "" {
			if !x.limited || len(o.Runs) > 0 {
				t.Fatal(x, o)
			}
			return
		}
		v, e := x.vol.MapObject("out", *o)
		if e != nil {
			t.Fatal(e)
		}
		b, ok, e := f.Exact(t.Context(), v, 0, int64(n))
		if e != nil || !ok || !bytes.Equal(b, body) {
			t.Fatal(e, ok, body, b)
		}
	})
}
