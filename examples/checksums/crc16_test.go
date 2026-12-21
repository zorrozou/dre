package checksums_test

import (
	"bytes"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"math/bits"
	"testing"
)

// Reference implementation shifts polynomial coefficients one bit at a
// time, converting reflected input and state to forward form explicitly.
func oracle16(seed uint16, data []byte, reflected bool) uint16 {
	poly := uint16(0x1021)
	if reflected {
		seed = bits.Reverse16(seed)
		poly = 0x8005
	}
	for _, v := range data {
		if reflected {
			v = bits.Reverse8(v)
		}
		for mask := byte(0x80); mask != 0; mask >>= 1 {
			mix := (seed&0x8000 != 0) != (v&mask != 0)
			seed <<= 1
			if mix {
				seed ^= poly
			}
		}
	}
	if reflected {
		return bits.Reverse16(seed)
	}
	return seed
}

func TestCRC16Pieces(t *testing.T) {
	p := []byte("123456789")
	if f.CRC16IBM(0, p) != 0xbb3d || f.CRC16IBM(0xffff, p) != 0x4b37 || f.CRC16ITU(0, p) != 0x31c3 ||
		f.CRC16ITU(0, []byte{0x70, 0x6a, 0x77}) != 0x3299 {
		t.Fatal("reference register")
	}
	for _, reflected := range []bool{false, true} {
		sum := f.CRC16ITU
		if reflected {
			sum = f.CRC16IBM
		}
		for seed := 0; seed < 65536; seed++ {
			q := []byte{byte(seed >> 8), byte(seed), 0, 0x51, 0xff, byte(seed ^ 0x81)}
			left := sum(uint16(seed), q[:seed%7])
			got := sum(sum(left, nil), q[seed%7:])
			if got != oracle16(uint16(seed), q, reflected) {
				t.Fatalf("seed %#x, reflected %v", seed, reflected)
			}
		}
	}
	// Skipping two bytes and replacing them by zeroes are different.
	b := bytes.Repeat([]byte{0xa1}, 64)
	seeded := f.CRC16IBM(0xffff, b[:30])
	if f.CRC16IBM(seeded, b[32:]) == f.CRC16IBM(f.CRC16IBM(seeded, []byte{0, 0}), b[32:]) {
		t.Fatal("excluded field")
	}
}

func FuzzCRC16(fz *testing.F) {
	fz.Add(uint16(0xffff), []byte("legacy"), uint16(1))
	fz.Add(uint16(0), []byte("pjw"), uint16(2))
	fz.Fuzz(func(t *testing.T, seed uint16, data []byte, cut uint16) {
		if len(data) > 4096 {
			return
		}
		i := int(cut) % (len(data) + 1)
		for _, reflected := range []bool{false, true} {
			calc := f.CRC16ITU
			if reflected {
				calc = f.CRC16IBM
			}
			if calc(calc(seed, data[:i]), data[i:]) != oracle16(seed, data, reflected) {
				t.Fatal("state")
			}
		}
	})
}
