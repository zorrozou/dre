package binary

// Fixed-size screen and drawing records. The bool marks output-bearing
// records, not proof that rendering would change any particular pixel.
func emfFixed(k int64) (int64, bool) {
	switch k {
	case 28, 33, 52, 59, 60, 61, 65, 66, 68:
		return 8, false
	case 16, 17, 18, 19, 20, 21, 22, 24, 25, 34, 37, 40, 48, 57, 58, 67, 98, 100, 101, 115:
		return 12, false
	case 9, 10, 11, 12, 13, 26, 27, 51:
		return 16, false
	case 29, 30, 31, 32, 39:
		return 24, false
	case 38:
		return 28, false
	case 23, 35:
		return 32, false
	case 36:
		return 36, false
	case 54:
		return 16, true
	case 15:
		return 20, true
	case 42, 43, 53, 62, 63, 64:
		return 24, true
	case 41:
		return 28, true
	case 44:
		return 32, true
	case 45, 46, 47, 55:
		return 40, true
	}
	return 0, false
}

func (r *emfReader) record(at, k, n int64) (bool, bool) {
	if size, draw := emfFixed(k); size != 0 {
		return n == size, draw
	}
	get := func(size int64) []byte {
		if n < size {
			return nil
		}
		return r.field(at, size)
	}
	switch k {
	case 2, 3, 4, 5, 6, 56, 85, 86, 87, 88, 89, 92:
		b := get(28)
		if b == nil {
			return false, false
		}
		stride := int64(8)
		if k >= 85 {
			stride = 4
		}
		count := emfInt(b, 24)
		need := 28 + stride*count
		switch k {
		case 2, 85:
			if count < 4 || (count-1)%3 != 0 {
				return false, false
			}
		case 5, 88:
			if count < 3 || count%3 != 0 {
				return false, false
			}
		case 3, 4, 86, 87:
			if count < 2 {
				return false, false
			}
		case 56, 92:
			need += emfRound(count)
		}
		return count > 0 && need == n, true
	case 7, 8, 90, 91:
		b := get(32)
		if b == nil {
			return false, false
		}
		stride := int64(8)
		if k >= 90 {
			stride = 4
		}
		groups, points := emfInt(b, 24), emfInt(b, 28)
		if groups < 1 || groups > 1<<15 || 32+groups*4+points*stride != n {
			return false, false
		}
		counts := r.field(at+32, groups*4)
		if counts == nil {
			return false, false
		}
		for j := 0; j < len(counts); j += 4 {
			c := emfInt(counts, j)
			if c < 2 || c > points {
				return false, false
			}
			points -= c
		}
		return points == 0, true
	case 49:
		b := get(16)
		return b != nil && le.Uint16(b[12:]) == 0x300 && n == 16+4*int64(le.Uint16(b[14:])), false
	case 50:
		b := get(20)
		return b != nil && n == 20+4*emfInt(b, 16), false
	case 70:
		b := get(12)
		return b != nil && n == 12+emfRound(emfInt(b, 8)), false
	case 71, 72, 73, 74, 75:
		base := int64(28)
		where := 24
		switch k {
		case 71:
			base = 32
		case 72:
			base = 40
		case 75:
			base, where = 16, 8
		}
		b := get(base)
		if b == nil || n != base+emfInt(b, where) {
			return false, false
		}
		if n == base {
			return k == 75 && emfInt(b, 12) == 5, false
		}
		if n-base < 32 {
			return false, false
		}
		region := r.field(at+base, 32)
		if region == nil || emfInt(region, 0) != 32 || emfInt(region, 4) != 1 {
			return false, false
		}
		total := 16 * emfInt(region, 8)
		return total == emfInt(region, 12) && n == base+32+total, k != 75
	case 76, 77, 80, 81, 93, 94, 95, 114, 116:
		return r.dib(at, k, n), k < 93 || k > 95
	case 82:
		// Only the common fixed LOGFONTW and EXTLOGFONTW layouts.
		return n == 104 || n == 332, false
	case 83, 84:
		b := get(76)
		if b == nil || emfInt(b, 24) < 1 || emfInt(b, 24) > 2 {
			return false, false
		}
		count, start, flags, spacing := emfInt(b, 44), emfInt(b, 48), emfInt(b, 52), emfInt(b, 72)
		stride := int64(1)
		if k == 84 {
			stride = 2
		}
		if count < 1 || start != 76 || flags&0x100 != 0 {
			return false, false
		}
		after := start + emfRound(count*stride)
		if spacing == 0 {
			return after == n, true
		}
		step := int64(4)
		if flags&0x2000 != 0 {
			step = 8
		}
		return spacing == after && n == after+step*count, true
	case 118:
		b := get(36)
		if b == nil {
			return false, false
		}
		vertices, shapes, mode := emfInt(b, 24), emfInt(b, 28), emfInt(b, 32)
		if vertices < 2 || shapes < 1 || mode > 2 {
			return false, false
		}
		stride := int64(8)
		if mode == 2 {
			stride = 12
		}
		return n == 36+16*vertices+shapes*stride, true
	}
	return false, false
}

// Require a tightly bounded, uncompressed RGB bitmap. Do not decode
// color tables, follow embedded profiles or invoke a graphics library.
func (r *emfReader) dib(at, k, n int64) bool {
	base, where := int64(108), 84
	switch k {
	case 76:
		base = 100
	case 80:
		base, where = 76, 48
	case 81:
		base, where = 80, 48
	case 93, 94:
		base, where = 32, 16
	case 95:
		base, where = 52, 12
	}
	if n < base {
		return false
	}
	fields := r.field(at, base)
	if fields == nil {
		return false
	}
	if k == 95 {
		base += 4 * emfInt(fields, 48)
		if n < base {
			return false
		}
	}
	meta, ml := emfInt(fields, where), emfInt(fields, where+4)
	data, dl := emfInt(fields, where+8), emfInt(fields, where+12)
	if ml == 0 && dl == 0 {
		return (k == 95 || k == 76 || k == 77) && n == base && (meta == 0 || meta == n) && (data == 0 || data == n)
	}
	if meta != base || ml < 40 || data != meta+ml || dl < 1 || data+emfRound(dl) != n {
		return false
	}
	h := r.field(at+meta, 40)
	if h == nil || le.Uint16(h[12:]) != 1 || emfInt(h, 16) != 0 {
		return false
	}
	header := emfInt(h, 0)
	if header != 40 && header != 108 && header != 124 {
		return false
	}
	width, height := int64(int32(le.Uint32(h[4:]))), int64(int32(le.Uint32(h[8:])))
	if height < 0 {
		height = -height
	}
	if width < 1 || height == 0 {
		return false
	}
	bits := int64(le.Uint16(h[14:]))
	colors := emfInt(h, 32)
	switch bits {
	case 1, 4, 8:
		if colors == 0 {
			colors = 1 << bits
		}
		if colors > 1<<bits {
			return false
		}
	case 16, 24, 32:
	default:
		return false
	}
	if ml != header+4*colors {
		return false
	}
	row := ((width*bits + 31) / 32) * 4
	declared := emfInt(h, 20)
	return row <= dl && dl%row == 0 && dl/row == height && (declared == 0 || declared == dl)
}
