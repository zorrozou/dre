package lzma

type lengthModel struct {
	choice        [2]probability
	short, medium [16][8]probability
	long          [256]probability
}

func (l *lengthModel) read(c *coder, k int) int {
	if c.bit(&l.choice[0]) == 0 {
		return 2 + c.tree(l.short[k][:], 3)
	}
	if c.bit(&l.choice[1]) == 0 {
		return 10 + c.tree(l.medium[k][:], 3)
	}
	return 18 + c.tree(l.long[:], 8)
}

type model struct {
	matches, repeatByte     [12][16]probability
	rep, zero, one, two     [12]probability
	newLength, repeatLength lengthModel
	slots                   [4][64]probability
	low                     [10][32]probability
	alignment               [16]probability
}

func (m *model) distance(c *coder, n int) uint32 {
	slot := c.tree(m.slots[min(n-2, 3)][:], 6)
	if slot < 4 {
		return uint32(slot)
	}
	bits := slot/2 - 1
	top := uint32(2+slot%2) << bits
	if slot < 14 {
		return top | c.reverse(m.low[slot-4][:], bits)
	}
	return top | c.direct(bits-4)<<4 | c.reverse(m.alignment[:], 4)
}

type decoder struct {
	model
	window
	lc                   int
	literalMask, posMask int
	literals             [][768]probability
	state                int
	offsets              [4]uint32 // actual distances, initially one byte
}

func (d *decoder) configure(p byte) error {
	lc, lp, pb := int(p)%9, int(p)/9%5, int(p)/45
	if pb > 4 {
		return ErrData
	}
	if lc+lp > 4 {
		return ErrUnsupported
	}
	d.lc, d.literalMask, d.posMask = lc, (1<<lp)-1, (1<<pb)-1
	count := 1 << (lp + lc)
	if cap(d.literals) < count {
		d.literals = make([][768]probability, count)
	}
	d.literals = d.literals[:count]
	return nil
}

func (d *decoder) resetState() {
	d.state = 0
	d.model = model{}
	clear(d.literals)
	d.offsets = [4]uint32{1, 1, 1, 1}
}

func (d *decoder) literal(c *coder) (byte, error) {
	var prev byte
	if d.pos != 0 {
		prev = d.back(1)
	}
	key := (int(d.pos)&d.literalMask)<<d.lc | int(prev)>>(8-d.lc)
	t := &d.literals[key]
	node := 1
	if d.state >= 7 {
		dist := d.offsets[0]
		if uint64(dist) > d.pos {
			return 0, ErrData
		}
		match := d.back(dist)
		for node < 256 {
			expect := int(match >> 7)
			match <<= 1
			b := c.bit(&t[(expect+1)*256+node])
			node = 2*node + b
			if b != expect {
				break
			}
		}
	}
	for node < 256 {
		node = node*2 + c.bit(&t[node])
	}
	switch {
	case d.state < 4:
		d.state = 0
	case d.state < 10:
		d.state -= 3
	default:
		d.state -= 6
	}
	return byte(node), c.err
}

// A repeat can select one of the four most recent distances. A one-byte
// repeat uses the latest distance and has its own state transition.
func (d *decoder) repeat(c *coder, k int) int {
	s := d.state
	if c.bit(&d.zero[s]) == 0 {
		if c.bit(&d.repeatByte[s][k]) == 0 {
			d.state = 9
			if s >= 7 {
				d.state = 11
			}
			return 1
		}
	} else {
		i := 1
		if c.bit(&d.one[s]) != 0 {
			i = 2 + c.bit(&d.two[s])
		}
		v := d.offsets[i]
		copy(d.offsets[1:i+1], d.offsets[:i])
		d.offsets[0] = v
	}
	d.state = 8
	if s >= 7 {
		d.state = 11
	}
	return d.repeatLength.read(c, k)
}
