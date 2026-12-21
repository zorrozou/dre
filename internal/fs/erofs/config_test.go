package erofs

import (
	"slices"
	"testing"
)

func TestCompressionConfig(t *testing.T) {
	raw := []byte{14, 0, 255, 255, 4, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 6, 0, 0, 5, 0, 0, 0, 0}
	var cfg compression
	if !cfg.parse(9, raw) || cfg.lz4Blocks != 4 || cfg.zstdWindow != 32768 || cfg.algorithms != 9 {
		t.Fatal(cfg)
	}
	original := cfg
	for n := range len(raw) {
		if cfg.parse(9, raw[:n]) || cfg != original {
			t.Fatal("short", n)
		}
	}
	for _, mask := range []uint16{0, 1, 2, 4, 8, 10, 65535} {
		if cfg.parse(mask, raw) || cfg != original {
			t.Fatal("unexpected mask", mask)
		}
	}
	for _, off := range []int{0, 2, 5, 6, 15, 16, 18, 19, 23} {
		x := slices.Clone(raw)
		x[off] ^= 255
		if cfg.parse(9, x) || cfg != original {
			t.Fatal("invalid config", off)
		}
	}
	if !cfg.parse(1, raw[:16]) || cfg.zstdWindow != 0 {
		t.Fatal(cfg)
	}
	if !cfg.parse(8, raw[16:]) || cfg.lz4Blocks != 0 {
		t.Fatal(cfg)
	}
}

func TestDeflateConfig(t *testing.T) {
	var c compression
	for i := range 256 {
		raw := []byte{6, 0, byte(i), 0, 0, 0, 0, 0}
		ok := i == 0 || i >= 8 && i <= 15
		if c.parse(4, raw) != ok || ok && int(c.deflateBits) != i {
			t.Fatal(i, c)
		}
		raw[7] = 1
		if c.parse(4, raw) {
			t.Fatal(i)
		}
	}
	all := []byte{14, 0, 255, 255, 4, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 6, 0, 15, 0, 0, 0, 0, 0, 6, 0, 0, 5, 0, 0, 0, 0}
	if !c.parse(13, all) || c.algorithms != 13 || c.deflateBits != 15 || c.zstdWindow != 32768 || c.lz4Blocks != 4 {
		t.Fatal(c)
	}
}

func FuzzClusterCounts(fz *testing.F) {
	fz.Add(uint16(0x0011), uint32(0xace), []byte{0, 16, 3, 40, 1, 0, 0, 0})
	fz.Add(uint16(0xf0ef), uint32(0xabcdef12), []byte{1})
	fz.Fuzz(func(t *testing.T, mask uint16, counts uint32, p []byte) {
		if len(p) > 8192 {
			return
		}
		var cfg compression
		cfg.parse(mask, p)
		for _, compact := range []bool{true, false} {
			entries := make([]zentry, min(16, len(p)/8))
			if compact {
				if len(p) == 32 {
					entries = make([]zentry, 16)
				}
				if len(p) == 8 {
					entries = make([]zentry, 2)
				}
				if unpackGroup(p, entries, true) != nil {
					continue
				}
			} else if readFull(p, entries, true) != nil {
				continue
			}
			_, _ = validateHeads(entries, int64(len(entries))*4096, 4096, counts, compact, true)
		}
		// Construct separate packed and complete tables from logical groups.
		// A physical count is present exactly on the first continuation.
		heads := []int{}
		packed := make([]byte, 32)
		full := make([]byte, 16*8)
		mask |= 1
		const first = 97
		le.PutUint32(packed[28:], first)
		total := uint32(0)
		var expected []uint32
		for i := 0; i < 16; {
			next := i + 1
			for next < 16 && (mask>>next)&1 == 0 {
				next++
			}
			n := 1 + int((counts>>(2*i))&3)%(next-i)
			heads = append(heads, i)
			expected = append(expected, uint32(n))
			for j := i; j < next; j++ {
				row := full[8*j:]
				var field uint16
				if j == i {
					le.PutUint16(row, 1)
					le.PutUint32(row[4:], first+total)
					field = 0x1000
				} else {
					back := uint16(j - i)
					if j == i+1 {
						back = 0x800 | uint16(n)
					}
					le.PutUint16(row, 2)
					le.PutUint16(row[4:], back)
					le.PutUint16(row[6:], uint16(next-j))
					if j == 15 && j != i+1 {
						back = 1
					}
					field = 0x2000 | back
				}
				for k := range 14 {
					pos := 14*j + k
					packed[pos/8] |= byte(field>>k&1) << (pos % 8)
				}
			}
			total += uint32(n)
			i = next
		}
		for _, compact := range []bool{false, true} {
			entries := make([]zentry, 16)
			var e error
			if compact {
				e = unpackGroup(packed, entries, true)
			} else {
				e = readFull(full, entries, true)
			}
			if e != nil {
				t.Fatal(e)
			}
			got, e := validateHeads(entries, 65536, 4096, total, compact, true)
			if e != nil || !slices.Equal(got, heads) {
				t.Fatal(mask, counts, compact, e, got, heads)
			}
			for i, h := range heads {
				if storedBlocks(entries, h) != expected[i] {
					t.Fatal(i, h)
				}
			}
			if _, e = validateHeads(entries, 65536, 4096, total+1, compact, true); e == nil {
				t.Fatal("bad allocation accepted")
			}
		}
	})
}

func TestBoundaryCount(t *testing.T) {
	// A counts entry in the first position refers to the previous group.
	var entries [4]zentry
	if e := unpackGroup([]byte{0, 16, 0, 16, 10, 0, 0, 0}, entries[:2], true); e != nil {
		t.Fatal(e)
	}
	if e := unpackGroup([]byte{2, 40, 0, 16, 11, 0, 0, 0}, entries[2:], true); e != nil {
		t.Fatal(e)
	}
	heads, e := validateHeads(entries[:], 16384, 4096, 4, true, true)
	if e != nil || !slices.Equal(heads, []int{0, 1, 3}) || entries[3].block != 13 {
		t.Fatal(entries, e)
	}
}
