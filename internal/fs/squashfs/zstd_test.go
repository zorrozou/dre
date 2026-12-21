package squashfs

import (
	"math"
	"testing"
)

func TestZstandardOptions(t *testing.T) {
	if !zstdOptions(nil) {
		t.Fatal("implicit default")
	}
	for n := 1; n <= 9; n++ {
		if zstdOptions(make([]byte, n)) {
			t.Fatal("accepted zero/invalid length", n)
		}
	}
	for _, v := range []int32{math.MinInt32, -131073, -131072, -100, -1, 0, 1, 15, 22, 23, math.MaxInt32} {
		data := le.AppendUint32(nil, uint32(v))
		if zstdOptions(data) != (v >= -131072 && v < 0 || v >= 1 && v <= 22) {
			t.Fatal(v)
		}
	}
	for _, n := range []int64{4096, 8192, 65536, 1 << 20} {
		d := disk{codec: "zstd", block: n}
		if d.window() != max(8192, n) {
			t.Fatal(n)
		}
		d.codec = "zlib"
		if d.window() != 0 {
			t.Fatal("zlib")
		}
	}
}
