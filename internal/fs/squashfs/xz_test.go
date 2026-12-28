package squashfs

import "testing"

func TestXZOptions(t *testing.T) {
	for b := int64(4096); b <= 1<<20; b *= 2 {
		if xzOptions(nil, b) != max(b, pageSize) {
			t.Fatal(b)
		}
		for _, n := range []int64{0, 1, 4096, 6144, 8192, 12288, 16384, 24576, 32768, 65536, 98304, 131072, 1 << 20, 1 << 21} {
			raw := make([]byte, 8)
			le.PutUint32(raw, uint32(n))
			supported := (n == 4096 && b == 4096) || (n >= 8192 && n <= b)
			if got := xzOptions(raw, b); (got != 0) != supported || got != 0 && got != max(n, pageSize) {
				t.Fatal(b, n, got)
			}
			le.PutUint32(raw[4:], 256)
			if xzOptions(raw, b) != 0 {
				t.Fatal("unknown flags")
			}
		}
	}
	for n := 1; n < 256; n++ {
		if xzOptions(make([]byte, n), 131072) != 0 {
			t.Fatal(n)
		}
	}
}
