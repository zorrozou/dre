package binary_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash/adler32"
	"testing"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	bin "github.com/zorrozou/dre/internal/validate/binary"
)

func lzopFixtures() [][]byte {
	var out [][]byte
	for _, sample := range []string{
		"894c5a4f000d0a1a0a104020a0094001050300000d000000006b31b76f00000000002c42033200000214000000222343ccb30561626364616263642000dc1c000d6162636461626364616263646162636411000000000000",
		"894c5a4f000d0a1a0a104020a0094002010300000d000000006b31b76f00000000002c0d032f00000214000000222343ccb30561626364616263642000dc1c000d6162636461626364616263646162636411000000000000",
		"894c5a4f000d0a1a0a104020a0100103090300110c000000006b31b76f00000000002892b51b000002140000000ddc5aa1d815616263642000f00c0011000000000000",
		"894c5a4f000d0a1a0a104020a0094001050300000c000000006b31b76f00000000002c34033100000214000000220561626364616263642000dc1c000d6162636461626364616263646162636411000000000000",
	} {
		p, e := hex.DecodeString(sample)
		if e != nil {
			panic(e)
		}
		out = append(out, p)
	}
	return out
}

func TestLzopStream(t *testing.T) {
	ctx := t.Context()
	for i, p := range lzopFixtures() {
		q := c.Request{MaxRecord: 1024, MaxExpanded: 532}
		v := archiveView(t, bytes.Repeat(p, 2), 1<<20)
		got, e := bin.Lzop(ctx, v, 0, nil, q)
		if e != nil || len(got) != 1 || got[0].End != int64(len(p)) || got[0].Result != "structured" {
			t.Fatal(i, got, e)
		}
		for cut := 1; cut < len(p); cut++ {
			x, e := bin.Lzop(ctx, archiveView(t, p[:cut], 4096), 0, nil, q)
			if e != nil || len(x) > 0 && x[0].Bounded() {
				t.Fatal(i, cut, x, e)
			}
		}
		if _, e := bin.Lzop(ctx, archiveView(t, p, 99), 0, nil, q); !errors.Is(e, c.ErrBudget) {
			t.Fatal(e)
		}
		q.MaxExpanded--
		fail, e := bin.Lzop(ctx, v, 0, nil, q)
		if e != nil || len(fail) != 1 || fail[0].Result != "unbounded" {
			t.Fatal(fail, e)
		}
		stopped, cancel := context.WithCancel(ctx)
		cancel()
		if _, e := bin.Lzop(stopped, v, 0, nil, q); !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
	}
	if _, e := content.LZO1XBlock(ctx, []byte{18, 42, 17, 0, 0}, 64<<20); !errors.Is(e, c.ErrCorrupt) {
		t.Fatal(e)
	}
	if _, e := content.LZO1XBlock(ctx, []byte{18, 42, 17, 0, 0}, 64<<20+1); !errors.Is(e, c.ErrRange) {
		t.Fatal(e)
	}
}

func FuzzLzop(f *testing.F) {
	base := lzopFixtures()
	for _, p := range base {
		f.Add(p)
	}
	f.Fuzz(func(t *testing.T, p []byte) {
		if len(p) > 8192 {
			return
		}
		wrapped := append(bytes.Clone(base[3][:38]), p...)
		wrapped = append(wrapped, 0, 0, 0, 0)
		block := bytes.Clone(base[3][:38])
		block = binary.BigEndian.AppendUint32(block, 532)
		block = binary.BigEndian.AppendUint32(block, uint32(len(p)))
		block = append(block, p...)
		block = append(block, 0, 0, 0, 0)
		head := bytes.Clone(p)
		if len(head) >= 38 {
			copy(head, bin.LzopMagic)
			binary.BigEndian.PutUint32(head[34:], adler32.Checksum(head[9:34]))
		}
		for _, raw := range [][]byte{p, wrapped, block, head} {
			if len(raw) == 0 {
				continue
			}
			v := archiveView(t, raw, 1<<20)
			q := c.Request{MaxRecord: int64(len(raw)), MaxExpanded: 8192}
			m, e := bin.Lzop(t.Context(), v, 0, nil, q)
			if e != nil || len(m) > 1 {
				t.Fatal(m, e)
			}
			if len(m) == 0 {
				continue
			}
			region, e := m[0].Region(v.Descriptor().Read, 0, q.MaxRecord)
			if e != nil {
				t.Fatal(m, e)
			}
			if !m[0].Bounded() {
				continue
			}
			if !bytes.Equal(raw[region.Length-4:region.Length], []byte{0, 0, 0, 0}) {
				t.Fatal(m)
			}
			q.MaxRecord = region.Length - 1
			x, e := bin.Lzop(t.Context(), v, 0, nil, q)
			if e != nil || len(x) > 0 && x[0].Bounded() {
				t.Fatal(x, e)
			}
		}
	})
}
