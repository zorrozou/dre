package binary_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
	bin "github.com/zorrozou/dre/internal/validate/binary"
)

// test/matroska.py, doc(cluster(block(b"\x80"*4),check=True)).
func mkvFixture(t testing.TB) []byte {
	t.Helper()
	raw, e := hex.DecodeString("1a45dfa3a34286810142f7810142f2810442f381084282886d6174726f736b61428781044285810218538067f31549a966a04d808a445245207772697465725741894452452074657374732ad7b1830f42401654ae6bb1aeafd7810173c581098381029c8101868d415f50434d2f494e542f4c4954e191b58840cf4000000000009f8101626481081f43b67593bf849f0c3e4ce78100a3888100008080808080")
	if e != nil {
		t.Fatal(e)
	}
	return raw
}

func TestMatroska(t *testing.T) {
	raw := mkvFixture(t)
	off := int64(11)
	b := append(make([]byte, off), raw...)
	b = append(b, raw...)
	for n := 1; n <= len(raw)*2; n++ {
		q := c.Request{MaxRecord: int64(n)}
		m, e := bin.Matroska(t.Context(), archiveView(t, b, 1<<22), off, nil, q)
		if e != nil || len(m) > 1 || len(m) == 1 && m[0].End > off+int64(n) {
			t.Fatal(n, m, e)
		}
		if n < len(raw) {
			if len(m) > 0 && m[0].Bounded() {
				t.Fatal(n, m)
			}
		} else if len(m) != 1 || m[0].End != off+int64(len(raw)) || m[0].Result != "structured" {
			t.Fatal(n, m)
		}
	}
	q := c.Request{MaxRecord: 1 << 20}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := bin.Matroska(ctx, archiveView(t, b, 1<<22), off, nil, q); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	for _, budget := range []int64{2, 25, 48, 79, 122} {
		if _, e := bin.Matroska(t.Context(), archiveView(t, b, budget), off, nil, q); !errors.Is(e, c.ErrBudget) {
			t.Fatal(budget, e)
		}
	}
	for i := len(raw) - 4; i < len(raw); i++ {
		bad := bytes.Clone(raw)
		bad[i] ^= 1
		m, e := bin.Matroska(t.Context(), archiveView(t, bad, 1<<22), 0, nil, q)
		if e != nil || len(m) != 1 || m[0].Result != "failed" {
			t.Fatal(i, m, e)
		}
	}
}

func FuzzMatroska(f *testing.F) {
	seed := mkvFixture(f)
	f.Add(seed, uint16(200))
	f.Add([]byte{0x81, 0, 0, 0x86, 1, 0x81, 65, 66}, uint16(600))
	f.Fuzz(func(t *testing.T, b []byte, limit uint16) {
		if len(b) < 1 || len(b) > 65536 {
			return
		}
		n := int64(limit) + 1
		items := [][]byte{b}
		if len(b) < 64 {
			// Also reach the lacing parser through a fresh sized Cluster.
			wrap := append(bytes.Clone(seed[:136]), []byte("\x1f\x43\xb6\x75")...)
			wrap = append(wrap, byte(0x80+5+len(b)), 0xe7, 0x81, 0, 0xa3, byte(0x80+len(b)))
			wrap = append(wrap, b...)
			wrap[44] = 0xff
			items = append(items, wrap)
		}
		for _, data := range items {
			m, e := bin.Matroska(t.Context(), archiveView(t, data, 1<<24), 0, nil, c.Request{MaxRecord: n})
			if e != nil || len(m) > 1 || len(m) != 0 && (m[0].End < 4 || m[0].End > min(int64(len(data)), n)) {
				t.Fatal(len(data), n, m, e)
			}
		}
	})
}
