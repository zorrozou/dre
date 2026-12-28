package zstd

import (
	"bytes"
	"encoding/binary"
	"io"
	"os"
	"testing"
)

func TestIndependent(t *testing.T) {
	file := os.Getenv("DRE_ZSTD_FRAMES")
	if file == "" {
		t.Skip("set by test/zstd.py")
	}
	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	count, total, encoded := 0, 0, 0
	var modes [4]int
	for {
		var pair [2]uint32
		if err = binary.Read(f, binary.BigEndian, &pair); err != nil {
			if err == io.EOF {
				break
			}
			t.Fatal(err)
		}
		if min(pair[0], pair[1]) < 1 || max(pair[0], pair[1]) > maxUnit {
			t.Fatal(pair)
		}
		in, plain := make([]byte, pair[0]), make([]byte, pair[1])
		if _, err = io.ReadFull(f, in); err != nil {
			t.Fatal(err)
		}
		if _, err = io.ReadFull(f, plain); err != nil {
			t.Fatal(err)
		}
		got, n, err := Decode(t.Context(), in, len(plain))
		if err != nil || n != len(in) || !bytes.Equal(got, plain) {
			t.Fatalf("case %d input %d want %d got %d read %d error %v start %x", count, len(in), len(plain), len(got), n, err, in[:min(80, len(in))])
		}
		r := bytes.NewReader(in)
		frame, frameErr := CheckFrame(t.Context(), r, int64(len(plain)))
		if frameErr != nil || frame.Checksum != (in[4]&4 != 0) || frame.Size != int64(len(plain)) || r.Len() != 0 {
			t.Fatal(count, frame, frameErr, r.Len())
		}
		index := int((in[4] >> 1) & 2)
		if in[4]&0xe0 != 0 {
			index++
		}
		modes[index]++
		reject := func(p []byte, limit int) {
			t.Helper()
			if got, n, err := Decode(t.Context(), p, limit); err == nil || got != nil || n != 0 {
				t.Fatal("accepted", count, len(p), limit, n)
			}
		}
		reject(in, len(plain)-1)
		reject(in[:len(in)-1], len(plain))
		if in[4]&4 != 0 {
			in[len(in)-1] ^= 1
			reject(in, len(plain))
		}
		total += len(plain)
		encoded += len(in)
		count++
	}
	if count != 1482 {
		t.Fatal(count)
	}
	for _, n := range modes {
		if n == 0 {
			t.Fatal(modes)
		}
	}
	t.Logf("%d frames, %d encoded bytes, %d original bytes, flags %v", count, encoded, total, modes)
}

func TestMutations(t *testing.T) {
	path := os.Getenv("DRE_ZSTD_MUTATED")
	if path == "" {
		t.Skip("set by test/zstd.py")
	}
	f, e := os.Open(path)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	var accepted, unchecked, checked, strict int
	for i := range 16384 {
		var item struct {
			Size, Limit, Want uint32
			Same              bool
		}
		if err := binary.Read(f, binary.BigEndian, &item); err != nil {
			t.Fatal(err)
		}
		if item.Size < 6 || item.Size > maxUnit || item.Want > item.Limit || item.Limit > 4096 {
			t.Fatal(item)
		}
		src, want := make([]byte, item.Size), make([]byte, item.Want)
		if _, err := io.ReadFull(f, src); err != nil {
			t.Fatal(err)
		}
		if _, err := io.ReadFull(f, want); err != nil {
			t.Fatal(err)
		}
		got, n, err := Decode(t.Context(), src, int(item.Limit))
		r := bytes.NewReader(src)
		frame, frameErr := CheckFrame(t.Context(), r, int64(item.Limit))
		if frameErr == nil && frame.Size > 0 && (err != nil || frame.Size != int64(len(got)) || len(src)-r.Len() != n) {
			t.Fatal(i, frame, frameErr, len(got), err)
		}
		if err == nil && frameErr != nil {
			t.Fatal(i, frameErr)
		}
		if err != nil || n != len(src) {
			if len(want) > 0 {
				strict++
			}
			continue
		}
		if len(want) == 0 || !bytes.Equal(got, want) {
			t.Fatalf("case %d got %d want %d start %x", i, len(got), len(want), src[:min(len(src), 80)])
		}
		accepted++
		if !item.Same {
			if src[4]&4 == 0 {
				unchecked++
			} else {
				checked++
			}
		}
	}
	if accepted == 0 || unchecked == 0 || checked != 0 {
		t.Fatal(accepted, unchecked, checked, strict)
	}
	t.Logf("16384 mutations accepted %d, changed payload without checksum %d with checksum %d, stricter %d", accepted, unchecked, checked, strict)
}
