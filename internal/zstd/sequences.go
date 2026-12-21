package zstd

import "encoding/binary"

// Section 3.1.1.3.2 of RFC 8878. Generate base values from the
// number of low bits supplied by the encoder for each length code.
type length struct{ base, width int }

func lengths(start, plain int, extensions ...int) []length {
	dst := make([]length, plain+len(extensions))
	for i := range dst {
		if i >= plain {
			dst[i].width = extensions[i-plain]
		}
		dst[i].base = start
		start += 1 << dst[i].width
	}
	return dst
}

var literalLengths = lengths(0, 16, 1, 1, 1, 1, 2, 2, 3, 3, 4, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16)
var matchLengths = lengths(3, 32, 1, 1, 1, 1, 2, 2, 3, 3, 4, 4, 5, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16)

const (
	ll = iota
	of
	ml
)

var predefined = func() (out [3]table) {
	// Default probability masses. Unlisted leading positions have
	// unit mass. The last symbols are placed in reverse order.
	for i, params := range [3]struct{ log, n, tail int }{
		{6, 36, 4}, {5, 29, 5}, {6, 53, 7},
	} {
		dist := make([]int, params.n)
		for k := range dist {
			dist[k] = 1
			if k >= params.n-params.tail {
				dist[k] = -1
			}
		}
		switch i {
		case ll:
			dist[0], dist[1] = 4, 3
			for k := 2; k <= 26; k++ {
				if k < 13 || k > 15 {
					dist[k] = 2
				}
			}
			dist[25] = 3
		case of:
			dist[6], dist[7], dist[8] = 2, 2, 2
		case ml:
			dist[1], dist[2] = 4, 3
			for k := 3; k <= 8; k++ {
				dist[k] = 2
			}
		}
		out[i].build(params.log, dist)
	}
	return
}()

// FSE tables persist across compressed blocks in this frame, including
// across intervening blocks that have no sequences.
func (d *decoder) tables(src []byte) ([]byte, bool) {
	if len(src) < 1 || src[0]&3 != 0 {
		return nil, false
	}
	modes := src[0]
	src = src[1:]
	for i, top := range [...]int{35, 31, 52} {
		switch (modes >> (6 - 2*i)) & 3 {
		case 0:
			d.active[i] = &predefined[i]
		case 1:
			if len(src) < 1 || int(src[0]) > top {
				return nil, false
			}
			d.custom[i].log = 0
			d.custom[i].rows[0] = cell{symbol: src[0]}
			d.active[i] = &d.custom[i]
			src = src[1:]
		case 2:
			used, ok := d.custom[i].readTable(src, [3]int{9, 8, 9}[i], top)
			if !ok {
				return nil, false
			}
			d.active[i] = &d.custom[i]
			src = src[used:]
		case 3:
			if d.active[i] == nil {
				return nil, false
			}
		}
	}
	return src, true
}

func (d *decoder) offset(value, literals int) int {
	history := &d.recent
	if value > 3 {
		*history = [3]int{value - 3, history[0], history[1]}
	} else {
		if literals == 0 {
			value++
		}
		switch value {
		case 2:
			history[0], history[1] = history[1], history[0]
		case 3:
			*history = [3]int{history[2], history[0], history[1]}
		case 4:
			*history = [3]int{history[0] - 1, history[0], history[1]}
		}
	}
	return history[0]
}

func (d *decoder) compressed(src []byte, limit int) bool {
	lits, seq, ok := d.literals(src, limit)
	if !ok || len(seq) < 1 {
		return false
	}
	n := int(seq[0])
	seq = seq[1:]
	if n == 255 {
		if len(seq) < 2 {
			return false
		}
		n = 0x7f00 + int(binary.LittleEndian.Uint16(seq))
		seq = seq[2:]
	} else if n >= 128 {
		if len(seq) < 1 {
			return false
		}
		n = (n-128)*256 + int(seq[0])
		seq = seq[1:]
	}
	// Every match produces at least three bytes.
	if n > (limit-len(lits))/3 {
		return false
	}
	if n == 0 {
		if len(seq) != 0 {
			return false
		}
		d.out = append(d.out, lits...)
		return true
	}
	stream, ok := d.tables(seq)
	if !ok {
		return false
	}
	r := backwards(stream)
	ltab, otab, mtab := d.active[ll], d.active[of], d.active[ml]
	ls, os, ms := r.read(ltab.log), r.read(otab.log), r.read(mtab.log)
	if r.left < 0 {
		return false
	}
	end := len(d.out) + limit
	for i := 0; i < n; i++ {
		lc, oc, mc := ltab.rows[ls], otab.rows[os], mtab.rows[ms]
		// A 1 MiB object without a dictionary cannot reach further.
		if oc.symbol > 20 {
			return false
		}
		value := (1 << oc.symbol) + r.read(int(oc.symbol))
		mcode, lcode := matchLengths[mc.symbol], literalLengths[lc.symbol]
		match := mcode.base + r.read(mcode.width)
		l := lcode.base + r.read(lcode.width)
		if r.left < 0 || l > len(lits) || match+len(lits) > end-len(d.out) {
			return false
		}
		distance := d.offset(value, l)
		if distance <= 0 || distance > d.window || distance > len(d.out)+l {
			return false
		}
		d.out = append(d.out, lits[:l]...)
		lits = lits[l:]
		// Grow from the beginning of the match to support overlaps.
		from := len(d.out) - distance
		for match > 0 {
			chunk := min(match, len(d.out)-from)
			d.out = append(d.out, d.out[from:from+chunk]...)
			match -= chunk
		}
		if i+1 < n {
			ls = lc.step(&r)
			ms = mc.step(&r)
			os = oc.step(&r)
			if r.left < 0 {
				return false
			}
		}
	}
	if r.left != 0 {
		return false
	}
	d.out = append(d.out, lits...)
	return true
}
