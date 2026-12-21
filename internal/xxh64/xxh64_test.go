package xxh64

import (
	"bytes"
	"encoding/binary"
	"io"
	"os"
	"testing"
)

func TestIndependent(t *testing.T) {
	path := os.Getenv("DRE_XXH64_CASES")
	if path == "" {
		t.Skip("set by test/xxh64.py")
	}
	file, e := os.Open(path)
	if e != nil {
		t.Fatal(e)
	}
	defer file.Close()
	var count, total int64
	for {
		var tc struct {
			Length              uint32
			Seed, Plain, Salted uint64
		}
		if err := binary.Read(file, binary.BigEndian, &tc); err != nil {
			if err == io.EOF {
				break
			}
			t.Fatal(err)
		}
		if tc.Length > 1<<20+1 {
			t.Fatal(tc)
		}
		src := make([]byte, tc.Length)
		if _, e = io.ReadFull(file, src); e != nil {
			t.Fatal(e)
		}
		if got := Checksum(src); got != tc.Plain {
			t.Fatal(count, tc, got)
		}
		h := New(tc.Seed)
		for _, step := range []int{1 + int(count%64), 31, 32, 33, len(src) + 1} {
			h.Reset()
			for at := 0; at < len(src); at += step {
				n := min(step, len(src)-at)
				if w, e := h.Write(src[at : at+n]); e != nil || w != n {
					t.Fatal(count, n, e, w)
				}
				if at == 0 && h.Sum64() != h.Sum64() {
					t.Fatal("destructive sum")
				}
			}
			if got := h.Sum64(); got != tc.Salted {
				t.Fatal(count, step, tc, got)
			}
		}
		count++
		total += int64(len(src))
	}
	if count != 4377 {
		t.Fatal(count)
	}
	t.Logf("XXH64 independent lengths %d bytes %d with two seeds and five split patterns", count, total)
}
func TestStable(t *testing.T) {
	for _, tc := range []struct {
		data string
		sum  uint64
	}{{"", 0xef46db3751d8e999}, {"abc", 0x44bc2cf5ad770999}, {"123456789", 0x8cb841db40e6ae83}} {
		if Checksum([]byte(tc.data)) != tc.sum {
			t.Fatal(tc)
		}
	}
	all := make([]byte, 256)
	for i := range all {
		all[i] = byte(i)
	}
	h := New(123456789)
	for i := range len(all) + 1 {
		h.Reset()
		if h.Sum64() != 0x5cad179d41c9195f {
			t.Fatal("reset")
		}
		h.Write(all[:i])
		h.Sum(nil)
		h.Write(nil)
		h.Write(all[i:])
		if h.Sum64() != 0x0aabee4a6c26d62b || !bytes.Equal(h.Sum([]byte{1}), binary.BigEndian.AppendUint64([]byte{1}, 0x0aabee4a6c26d62b)) {
			t.Fatal(i, h.Sum64())
		}
	}
	if Checksum(all) != 0x1facbe8406cd904b {
		t.Fatal("zero seed")
	}
}

func FuzzPartitions(f *testing.F) {
	f.Add([]byte("123456789"), uint64(1), uint8(4))
	f.Add(bytes.Repeat([]byte("01234567"), 8), uint64(0), uint8(31))
	f.Fuzz(func(t *testing.T, src []byte, seed uint64, step uint8) {
		if len(src) > 8192 {
			return
		}
		h, q := New(seed), New(seed)
		h.Write(src)
		for len(src) > 0 {
			n := min(len(src), int(step)+1)
			want := q.Sum64()
			if binary.BigEndian.Uint64(q.Sum(nil)) != want {
				t.Fatal("sum order")
			}
			q.Write(src[:n])
			src = src[n:]
		}
		if h.Sum64() != q.Sum64() {
			t.Fatal(seed, step)
		}
	})
}
