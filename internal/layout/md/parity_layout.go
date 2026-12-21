package md

import (
	"fmt"
	c "github.com/zorrozou/dre/internal/contracts"
)

// row describes the slots used by one Linux MD parity stripe. Data order and
// the order for the RAID6 Q calculation are distinct.
type row struct {
	p, q    int
	data    []int
	factors []byte
}

func parityRow(level int, layout uint32, width int, index int64) (row, error) {
	r := row{p: -1, q: -1}
	if index < 0 || width > maxSlots || !(level == 5 && width >= 2 || level == 6 && width >= 4) {
		return r, c.ErrRange
	}
	base := layout
	n := width
	ddf := level == 6 && layout >= 8 && layout <= 10
	if level == 6 && layout >= 16 && layout <= 20 {
		n--
		r.q = n
		base -= 16
	}
	if ddf {
		base = map[uint32]uint32{8: 1, 9: 0, 10: 2}[layout]
	}
	pos := int(index % int64(n))
	if ddf && layout == 9 {
		pos = (pos + 1) % n
	}
	switch base {
	case 0, 2:
		r.p = n - 1 - pos
	case 1, 3:
		r.p = pos
	case 4:
		r.p = 0
	case 5:
		r.p = width - 1
		if level == 6 {
			r.p--
		}
	default:
		return r, fmt.Errorf("%w: unsupported RAID%d layout %d", c.ErrGrant, level, layout)
	}
	if level == 6 && r.q < 0 {
		r.q = (r.p + 1) % width
		if ddf && layout == 10 {
			r.q = (r.p + width - 1) % width
		}
	}
	// Asymmetric layouts restart at slot zero. Symmetric layouts resume
	// immediately after rotating parity, skipping both parity positions.
	start := 0
	if base == 2 || base == 3 {
		start = (r.p + 1) % width
	}
	for i := 0; i < width; i++ {
		slot := (start + i) % width
		if slot != r.p && slot != r.q {
			r.data = append(r.data, slot)
		}
	}
	if level == 6 {
		r.factors = make([]byte, width)
		first := (r.q + 1) % width
		if ddf {
			first = 0
			if width > 255 {
				return r, c.ErrRange
			}
		}
		factor := byte(1)
		for k := 0; k < width; k++ {
			slot := (first + k) % width
			if slot != r.p && slot != r.q {
				r.factors[slot] = factor
			} else if !ddf {
				continue
			}
			factor = twice(factor)
		}
	}
	return r, nil
}

// Linux RAID6 uses the byte field with reduction polynomial 0x11d.
// The precomputed table is immutable and shared by all read-only views.
func twice(b byte) byte {
	c := b << 1
	if b&0x80 != 0 {
		c ^= 0x1d
	}
	return c
}

var products, reciprocals = parityTables()

func parityTables() ([256][256]byte, [256]byte) {
	var t [256][256]byte
	var inv [256]byte
	for i := 1; i < 256; i++ {
		for j := 1; j < 256; j++ {
			var p byte
			for b, x := byte(i), j; x != 0; x >>= 1 {
				if x&1 != 0 {
					p ^= b
				}
				b = twice(b)
			}
			t[i][j] = p
			if p == 1 {
				inv[i] = byte(j)
			}
		}
	}
	return t, inv
}
