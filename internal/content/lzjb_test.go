package content

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"os"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

func TestLZJB(t *testing.T) {
	x := []byte{4, 'a', 'b', 4, 2}
	ctx := t.Context()
	out, pad, e := decodeLZJB(ctx, x, 6)
	if e != nil || string(out) != "ababab" || pad != 0 {
		t.Fatal(out, pad, e)
	}
	for _, bad := range [][]byte{nil, {0}, {1}, {1, 0}, {1, 0, 0}, {1, 0, 1}, {2, 'a', 0, 0}, {2, 'a', 0, 2}, {2, 'a', 252, 1}} {
		if b, _, e := decodeLZJB(ctx, bad, 6); e == nil || b != nil {
			t.Fatal(bad, e)
		}
	}
	for _, bad := range []int64{-1, 0, 5, 7, MaxUnit + 1} {
		if b, _, e := decodeLZJB(ctx, x, bad); e == nil || b != nil {
			t.Fatal(bad, e)
		}
	}
	u := &unitView{codec: "lzjb", alignment: 512, minimum: 6, d: c.ViewDescriptor{Read: c.Span{Length: 6}}}
	sector := append(x, make([]byte, 507)...)
	if b, p, e := u.decode(ctx, sector); e != nil || p != 507 || !bytes.Equal(b, out) {
		t.Fatal(b, p, e)
	}
	sector[511] = 1
	if b, _, e := u.decode(ctx, sector); b != nil || e == nil {
		t.Fatal("nonzero padding")
	}
	if b, _, e := u.decode(ctx, append(x, make([]byte, 512)...)); b != nil || e == nil {
		t.Fatal("whole sector of padding")
	}
	stop, cancel := context.WithCancel(ctx)
	cancel()
	if b, _, e := decodeLZJB(stop, x, 6); b != nil || e != context.Canceled {
		t.Fatal(e)
	}
}

func TestLibLZJB(t *testing.T) {
	path := os.Getenv("DRE_LZJB_CASES")
	if path == "" {
		t.Skip("optional OpenZFS reference cases")
	}
	if os.Getenv("DRE_REMOTE_LAB") != "1" {
		t.Fatal("designated lab only")
	}
	fd, e := os.Open(path)
	if e != nil {
		t.Fatal(e)
	}
	defer fd.Close()
	var count, total int
	for {
		var hdr [2]uint32
		e = binary.Read(fd, binary.LittleEndian, &hdr)
		if e == io.EOF {
			break
		}
		if e != nil || hdr[0] < 1 || hdr[0] >= hdr[1] || hdr[1] > MaxUnit {
			t.Fatal(e, hdr)
		}
		b, want := make([]byte, hdr[0]), make([]byte, hdr[1])
		if _, e = io.ReadFull(fd, b); e != nil {
			t.Fatal(e)
		}
		if _, e = io.ReadFull(fd, want); e != nil {
			t.Fatal(e)
		}
		got, extra, e := decodeLZJB(t.Context(), b, int64(len(want)))
		if e != nil || extra != 0 || !bytes.Equal(got, want) {
			t.Fatal(count, hdr, e)
		}
		count++
		total += len(want)
	}
	if count < 1000 {
		t.Fatal(count)
	}
	t.Logf("LZJB independent %d compressed blocks %d original bytes", count, total)
}
func FuzzLZJB(fz *testing.F) {
	fz.Add([]byte{4, 'a', 'b', 4, 2}, uint16(5))
	fz.Fuzz(func(t *testing.T, b []byte, n uint16) {
		if len(b) > 16384 {
			return
		}
		size := int64(n%4096 + 1)
		got, pad, e := decodeLZJB(t.Context(), b, size)
		if e != nil {
			if got != nil || pad != 0 {
				t.Fatal("partial")
			}
			return
		}
		if int64(len(got)) != size || pad < 0 || pad >= int64(len(b)) {
			t.Fatal(size, len(got), pad)
		}
		// Re-encode as literal-only groups with independent flag bytes.
		var plain []byte
		for j := 0; j < len(got); j += 8 {
			plain = append(plain, 0)
			plain = append(plain, got[j:min(j+8, len(got))]...)
		}
		check, extra, e := decodeLZJB(t.Context(), plain, size)
		if e != nil || extra != 0 || !bytes.Equal(check, got) {
			t.Fatal("literal round trip")
		}
	})
}
