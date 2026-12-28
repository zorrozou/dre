package xxh32

import "testing"

func TestOracle(t *testing.T) {
	// Values from libxxhash 0.8.3 on independent byte sequences.
	for n, want := range map[int]uint32{0: 0x02cc5d05, 1: 0xcf65b03e, 7: 0xa74336dc, 15: 0x57c01ece, 16: 0xb72837f4, 17: 0x7c77adc2, 31: 0xef24f709, 32: 0x830741c1, 63: 0x4c80747b, 256: 0xe5334a50, 65537: 0xc72ed498} {
		raw := make([]byte, n)
		for i := range raw {
			raw[i] = byte(i % 251)
		}
		if got := Checksum(raw); got != want {
			t.Fatalf("length %d whole %x want %x", n, got, want)
		}
		for _, step := range []int{1, 3, 15, 16, 17, 29, 61, 4096} {
			d := New()
			for j := 0; j < n; j += step {
				d.Update(raw[j:min(n, j+step)])
				_ = d.Sum32()
				d.Update(nil)
			}
			if d.Sum32() != want {
				t.Fatal(n, step)
			}
		}
	}
}
