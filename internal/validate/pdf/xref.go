package pdf

import (
	"bytes"
	"compress/zlib"
	"io"
)

const (
	maxEntries = 1 << 17
	maxSize    = 1 << 30
	maxSection = 8 << 20
)

type entry struct {
	kind    byte // 0 free, 1 file offset, 2 compressed object in a stream
	at, gen int64
}
type section struct {
	size, prev         int64
	root               value
	rows               map[int64]entry
	stream             bool
	object, generation int64
	missingSelf        bool
}

func (x *section) add(id int64, t byte, off, gen int64) bool {
	if id < 0 || id >= maxSize || off < 0 || gen < 0 || len(x.rows) >= maxEntries || t > 2 || t != 2 && gen > 65535 || t == 2 && gen >= maxEntries || id == 0 && t != 0 || t != 0 && off == 0 {
		return false
	}
	if _, exists := x.rows[id]; exists {
		return false
	}
	x.rows[id] = entry{t, off, gen}
	return true
}

func (x *section) trailer(d dictionary) bool {
	x.size = d.number("/Size", -1)
	x.prev = d.number("/Prev", 0)
	x.root = d["/Root"]
	if x.size < 1 || x.size > maxSize || x.prev < 0 || x.root.kind != "" && x.root.kind != "ref" || d["/XRefStm"].kind != "" {
		return false
	}
	if x.prev == 0 && d["/Prev"].kind != "" {
		return false
	}
	for id := range x.rows {
		if id >= x.size {
			return false
		}
	}
	return true
}

// Parse fixed-width offsets and generation numbers. Accept ordinary
// horizontal padding or CRLF between records without assuming a stride.
func (l *lexer) table(x *section) bool {
	for !l.word("trailer") {
		base, count := l.number(), l.number()
		if base < 0 || count < 1 || count > maxEntries-int64(len(x.rows)) || base > maxSize-count {
			return false
		}
		for j := int64(0); j < count; j++ {
			l.skip()
			start := l.p
			at := l.number()
			if at < 0 || l.p-start != 10 {
				return false
			}
			l.skip()
			start = l.p
			gen := l.number()
			if gen < 0 || l.p-start != 5 {
				return false
			}
			var kind byte
			if l.word("n") {
				kind = 1
			} else if !l.word("f") {
				return false
			}
			if !x.add(base+j, kind, at, gen) {
				return false
			}
		}
	}
	d := l.parse(0)
	return d.kind == "dict" && len(x.rows) > 0 && x.trailer(d.dict)
}

func field(b []byte, fallback int64) int64 {
	if len(b) == 0 {
		return fallback
	}
	var x uint64
	for _, c := range b {
		x = x<<8 | uint64(c)
	}
	return int64(x)
}

func (l *lexer) streamTable(x *section, left *int64) bool {
	id, g := l.number(), l.number()
	if id <= 0 || g < 0 || g > 65535 || !l.word("obj") {
		return false
	}
	dict := l.parse(0)
	d := dict.dict
	if d["/Type"].kind != "/XRef" || !x.trailer(d) || id >= x.size || !l.word("stream") || !l.eol() {
		return false
	}
	n := d.number("/Length", -1)
	if n <= 0 || n > int64(len(l.b)-l.p) {
		return false
	}
	b := l.b[l.p : l.p+int(n)]
	l.p += int(n)
	if !l.word("endstream") || !l.word("endobj") {
		return false
	}
	w := d["/W"].list
	if len(w) != 3 {
		return false
	}
	for _, v := range w {
		if v.kind != "int" || v.n > 8 {
			return false
		}
	}
	a, c := int(w[0].n), int(w[0].n+w[1].n)
	width := c + int(w[2].n)
	if width == 0 {
		return false
	}
	index := d["/Index"].list
	if d["/Index"].kind == "" {
		index = []value{{kind: "int"}, {kind: "int", n: x.size}}
	}
	if len(index) == 0 || len(index)%2 != 0 {
		return false
	}
	var count int64
	for i := 0; i < len(index); i += 2 {
		k, n := index[i], index[i+1]
		if k.kind != "int" || n.kind != "int" || n.n < 1 || n.n > maxEntries-count || k.n > x.size-n.n {
			return false
		}
		count += n.n
	}
	data, ok := xrefBytes(d, b, width, int(count), left)
	if !ok {
		return false
	}
	for i := 0; i < len(index); i += 2 {
		for j := int64(0); j < index[i+1].n; j++ {
			t := field(data[:a], 1)
			if t < 0 || t > 2 || !x.add(index[i].n+j, byte(t), field(data[a:c], 0), field(data[c:width], 0)) {
				return false
			}
			data = data[width:]
		}
	}
	x.stream = true
	x.object, x.generation = id, g
	return len(data) == 0
}

func xrefBytes(d dictionary, b []byte, width, count int, left *int64) ([]byte, bool) {
	filter, params := d["/Filter"], d["/DecodeParms"]
	if filter.kind == "list" && len(filter.list) == 1 {
		filter = filter.list[0]
	}
	if params.kind == "list" && len(params.list) == 1 {
		params = params.list[0]
	}
	if params.kind != "" && params.kind != "dict" {
		return nil, false
	}
	p := params.dict
	predictor := p.number("/Predictor", 1)
	if predictor != 1 && (predictor < 10 || predictor > 15 || p.number("/Columns", 1) != int64(width) || p.number("/Colors", 1) != 1 || p.number("/BitsPerComponent", 8) != 8) {
		return nil, false
	}
	stride := width
	if predictor != 1 {
		stride++
	}
	want := stride * count
	if int64(want) > *left {
		return nil, false
	}
	*left -= int64(want)
	switch filter.kind {
	case "":
		if params.kind != "" || len(b) != want {
			return nil, false
		}
		return b, true
	case "/FlateDecode", "/Fl":
		r := bytes.NewReader(b)
		z, e := zlib.NewReader(r)
		if e != nil {
			return nil, false
		}
		data, e := io.ReadAll(io.LimitReader(z, int64(want+1)))
		closeErr := z.Close()
		if e != nil || closeErr != nil || len(data) != want || r.Len() != 0 {
			return nil, false
		}
		if predictor == 1 {
			return data, true
		}
		return undoRows(data, width, count)
	default:
		return nil, false
	}
}

// For 8-bit, one-component PNG predictors the left neighbor is one byte
// back. Reuse the bounded decoded buffer, dropping the row selectors.
func undoRows(b []byte, width, count int) ([]byte, bool) {
	at := 0
	for i := 0; i < count; i++ {
		src := i * (width + 1)
		code := b[src]
		if code > 4 {
			return nil, false
		}
		for j := 0; j < width; j++ {
			var a, u, c int
			if j > 0 {
				a = int(b[at-1])
			}
			if i > 0 {
				u = int(b[at-width])
				if j > 0 {
					c = int(b[at-width-1])
				}
			}
			n := 0
			switch code {
			case 1:
				n = a
			case 2:
				n = u
			case 3:
				n = (a + u) / 2
			case 4:
				pa, pb, pc := abs(u-c), abs(a-c), abs(a+u-2*c)
				switch {
				case pa <= pb && pa <= pc:
					n = a
				case pb <= pc:
					n = u
				default:
					n = c
				}
			}
			b[at] = b[src+1+j] + byte(n)
			at++
		}
	}
	return b[:at], true
}
func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

func parseSection(b []byte, left *int64) (section, int, bool) {
	l := lexer{b: b}
	x := section{rows: map[int64]entry{}}
	if len(b) == 0 || white(b[0]) || b[0] == '%' {
		return x, 0, false
	}
	if l.word("xref") {
		if !l.table(&x) {
			return x, 0, false
		}
	} else if !l.streamTable(&x, left) {
		return x, 0, false
	}
	l.spaces()
	return x, l.p, true
}
