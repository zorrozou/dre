package biff

const (
	blank    = 0x0201
	mulBlank = 0x00be
	number   = 0x0203
	rk       = 0x027e
	mulRK    = 0x00bd
	boolean  = 0x0205
	labelSST = 0x00fd
	formula  = 0x0006
)

type grid struct {
	top, bottom uint32
	left, right uint16
	next        int
}

func (g *grid) dimensions(b []byte) bool {
	if len(b) != 14 {
		return false
	}
	g.top, g.bottom = le.Uint32(b), le.Uint32(b[4:])
	g.left, g.right = le.Uint16(b[8:]), le.Uint16(b[10:])
	return g.top <= g.bottom && g.top < 65536 && g.bottom <= 65536 && g.left <= g.right && g.left < 256 && g.right <= 256
}

func (d *decoder) cells(g *grid, tag uint16, b []byte) bool {
	if len(b) < 6 {
		return false
	}
	row, col := uint32(le.Uint16(b)), le.Uint16(b[2:])
	at := int(row)*256 + int(col)
	if row < g.top || row >= g.bottom || col < g.left || col >= g.right || at < g.next {
		return false
	}
	cols := 1
	if tag == mulBlank || tag == mulRK {
		stride := 2
		if tag == mulRK {
			stride = 6
		}
		last := le.Uint16(b[len(b)-2:])
		if last <= col || last >= g.right {
			return false
		}
		cols = int(last-col) + 1
		if len(b) != 6+stride*cols {
			return false
		}
		for i := 0; i < cols; i++ {
			if int(le.Uint16(b[4+i*stride:])) >= d.formats {
				return false
			}
		}
	} else {
		if int(le.Uint16(b[4:])) >= d.formats {
			return false
		}
		switch tag {
		case number:
			if len(b) != 14 {
				return false
			}
		case rk:
			if len(b) != 10 {
				return false
			}
		case blank:
			if len(b) != 6 {
				return false
			}
		case boolean:
			if len(b) != 8 || b[7] > 1 || b[7] == 0 && b[6] > 1 {
				return false
			}
		case labelSST:
			if len(b) != 10 || le.Uint32(b[6:]) >= uint32(d.stats.Strings) {
				return false
			}
			if d.query != nil && !d.query.Reference(d.current, int(row)+1, int(col)+1, int(le.Uint32(b[6:]))) {
				return false
			}
			d.refs++
		case formula:
			if len(b) < 22 || int(le.Uint16(b[20:])) > len(b)-22 {
				return false
			}
		default:
			return false
		}
	}
	g.next = at + cols
	if tag != blank && tag != mulBlank {
		d.stats.Cells += cols
	}
	return true
}

func (d *decoder) sheet() bool {
	if !d.start(0x0010) {
		return false
	}
	var g grid
	seenBool, seenDimensions := false, false
	for {
		tag, b, ok := d.record()
		if !ok {
			return false
		}
		switch tag {
		case eof:
			return len(b) == 0 && seenBool && seenDimensions
		case bof, boundSheet, codePage, xf, sst, more, 0x0204, 0x00d6:
			return false
		case wsBool:
			if seenBool || len(b) != 2 || le.Uint16(b)&0x10 != 0 {
				return false
			}
			seenBool = true
		case dimensions:
			if !seenBool || seenDimensions || !g.dimensions(b) {
				return false
			}
			seenDimensions = true
		case blank, mulBlank, number, rk, mulRK, boolean, labelSST, formula:
			if !seenDimensions || !d.cells(&g, tag, b) {
				return false
			}
		}
	}
}
