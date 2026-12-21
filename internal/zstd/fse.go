package zstd

import "math/bits"

// Each table cell emits a symbol. Its transition interval spans
// 1<<width states starting at base.
type cell struct {
	base          uint16
	width, symbol uint8
}
type table struct {
	log  int
	rows [512]cell
}

// readTable parses a normalized distribution in forward bit order.
// A count of -1 occupies one slot, at the high end of the table.
func (t *table) readTable(src []byte, logMax, maxSymbol int) (int, bool) {
	r := forward{p: src}
	log := 5 + r.read(4)
	if r.pos < 0 || log > logMax {
		return 0, false
	}
	var counts [53]int
	remaining := 1 << log
	n, present := 0, 0
	for remaining > 0 {
		if n > maxSymbol {
			return 0, false
		}
		// There are remaining+2 outcomes. Use short codes below cut.
		w := bits.Len(uint(remaining + 1))
		cut := (1 << w) - remaining - 2
		value := r.read(w - 1)
		if value >= cut && r.read(1) == 1 {
			value += (1 << (w - 1)) - cut
		}
		if r.pos < 0 {
			return 0, false
		}
		count := value - 1
		counts[n] = count
		n++
		if count == 0 {
			for {
				extra := r.read(2)
				n += extra
				if r.pos < 0 || n > maxSymbol {
					return 0, false
				}
				if extra < 3 {
					break
				}
			}
		} else {
			present++
			if count < 0 {
				count = 1
			}
			remaining -= count
		}
	}
	if remaining != 0 || present < 2 {
		return 0, false
	}
	t.build(log, counts[:n])
	return (r.pos + 7) / 8, true
}

// build takes a validated distribution summing to 2^log. Positions
// for ordinary symbols advance by an odd stride through the table.
func (t *table) build(log int, counts []int) {
	t.log = log
	size := 1 << log
	upper := size
	var next [53]int
	for sym, count := range counts {
		if count < 0 {
			upper--
			t.rows[upper].symbol = uint8(sym)
			count = 1
		}
		next[sym] = count
	}
	stride := size/2 + size/8 + 3
	pos := 0
	for sym, count := range counts {
		for range count {
			t.rows[pos].symbol = uint8(sym)
			for {
				pos = (pos + stride) & (size - 1)
				if pos < upper {
					break
				}
			}
		}
	}
	for i := range size {
		row := &t.rows[i]
		val := next[row.symbol]
		next[row.symbol]++
		w := log + 1 - bits.Len(uint(val))
		row.width = uint8(w)
		row.base = uint16((val << w) - size)
	}
}

func (c cell) step(s *reverse) int {
	return int(c.base) + s.read(int(c.width))
}
