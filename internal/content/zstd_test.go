package content

import (
	"bytes"
	"context"
	"encoding/hex"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

func TestZstdUnit(t *testing.T) {
	p, e := hex.DecodeString("28b52ffd2478550000186162630100d2d40d01e599dbf8")
	if e != nil {
		t.Fatal(e)
	}
	padded := make([]byte, 32)
	copy(padded, p)
	u := unitView{codec: "zstd", d: c.ViewDescriptor{Read: c.Span{Length: 120}}, minimum: 120}
	for _, tc := range []struct {
		data      []byte
		alignment int64
		pass      bool
	}{
		{p, 0, true}, {padded, 0, false}, {padded, 16, true}, {padded, 8, false},
		{append(bytes.Clone(p), p...), 0, false}, {append(bytes.Clone(padded), make([]byte, 16)...), 16, false},
	} {
		u.alignment = tc.alignment
		out, pad, e := u.decode(t.Context(), tc.data)
		if tc.pass {
			if e != nil || pad != int64(len(tc.data)-len(p)) || !bytes.Equal(out, bytes.Repeat([]byte("abc"), 40)) {
				t.Fatal(out, pad, e)
			}
		} else if e != c.ErrCorrupt || out != nil || pad != 0 {
			t.Fatal(e, pad)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, e := u.decode(ctx, p); e != context.Canceled {
		t.Fatal(e)
	}
}
