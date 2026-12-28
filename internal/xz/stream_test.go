package xz

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"io"
	"testing"

	"github.com/zorrozou/dre/internal/lzma"
)

const fixture = "fd377a585a0000016922de360200210116000000742fe5a3e004af00115d0020908476c9740b9d090e1ffd772fd7cc0000000000a1037b9f000129b009000000bdc7398e3e300d8b020000000001595a"

func TestStream(t *testing.T) {
	b, e := hex.DecodeString(fixture)
	if e != nil {
		t.Fatal(e)
	}
	src := bytes.NewReader(append(bytes.Clone(b), b...))
	var decoded bytes.Buffer
	r, e := Decode(t.Context(), src, &decoded, 1200)
	if e != nil || r.Plain != 1200 || r.Stored != int64(len(b)) || r.Check != 1 || r.Blocks != 1 || src.Len() != len(b) || !bytes.Equal(decoded.Bytes(), bytes.Repeat([]byte("ABCD"), 300)) {
		t.Fatal(r, e)
	}
	if _, e = Decode(t.Context(), src, nil, 1199); e != lzma.ErrLimit {
		t.Fatal(e)
	}
	for i := 0; i < len(b); i++ {
		if _, e = Decode(t.Context(), bytes.NewReader(b[:i]), nil, 1200); !errors.Is(e, io.EOF) {
			t.Fatal(i, e)
		}
		broken := bytes.Clone(b)
		broken[i] ^= 1
		// liblzma also accepts changing the literal contexts from 3 to 2
		// on this tiny payload. Its output, covered by CRC32, is identical.
		decoded.Reset()
		_, e = Decode(t.Context(), bytes.NewReader(broken), &decoded, 1200)
		if i == 29 {
			if e != nil || !bytes.Equal(decoded.Bytes(), bytes.Repeat([]byte("ABCD"), 300)) {
				t.Fatal("alternate encoding", e)
			}
		} else if e == nil {
			t.Fatal("changed byte", i)
		}
	}
	for _, bad := range [][]byte{{128, 0}, {129, 128, 0}, bytes.Repeat([]byte{128}, 10)} {
		if _, e = vli(bytes.NewReader(bad)); e != ErrData {
			t.Fatal(e)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e = Decode(ctx, bytes.NewReader(b), nil, 1200); e != context.Canceled {
		t.Fatal(e)
	}
}
func FuzzXZ(f *testing.F) {
	b, _ := hex.DecodeString(fixture)
	f.Add(b)
	f.Add(b[12:24])
	f.Add([]byte(Magic))
	f.Fuzz(func(t *testing.T, b []byte) {
		if len(b) > 1<<17 {
			return
		}
		_, _ = properties(b)
		src := bytes.NewReader(b)
		r, e := Decode(t.Context(), src, nil, 1<<16)
		if e == nil {
			if r.Stored < 32 || r.Stored != int64(len(b)-src.Len()) || r.Plain < 0 || r.Plain > 1<<16 {
				t.Fatal(r)
			}
			var dst bytes.Buffer
			out, err := Decode(t.Context(), bytes.NewReader(b[:r.Stored]), &dst, r.Plain)
			if err != nil || r != out || int64(dst.Len()) != r.Plain {
				t.Fatal(r, out, err)
			}
		}
	})
}
