package binary

// Track-fragment defaults are local to one traf. Decode explicit
// offsets relative to the start of the candidate or the current moof,
// never relative to a disk or the previous scanned file.
import "math"

func (r *mpReader) checkFragments(index mpBox) bool {
	if len(r.moofs) == 0 {
		return index.kind == "" && !r.hasMovieExt
	}
	if !r.hasMovieExt {
		return false
	}
	r.fragments = make(map[int64]bool)
	var prev uint32
	for i, m := range r.moofs {
		r.fragmentStart = m.end
		r.fragmentEnd = r.limit
		if i+1 < len(r.moofs) {
			r.fragmentEnd = r.moofs[i+1].start
		}
		var sequence uint32
		var got bool
		var trafs int
		inherited := uint64(m.start)
		ok := r.children(m, func(x mpBox) bool {
			switch x.kind {
			case "mfhd":
				p := r.head(x, 8)
				if p == nil || x.size() != 8 || be.Uint32(p) != 0 || got || trafs > 0 {
					return false
				}
				sequence = be.Uint32(p[4:])
				got = true
			case "traf":
				trafs++
				var ok bool
				inherited, ok = r.traf(x, m, inherited)
				return ok
			}
			return true
		})
		if !ok || !got || trafs == 0 || i > 0 && sequence <= prev {
			return false
		}
		prev = sequence
		r.fragments[m.start] = true
	}
	return index.kind == "" || r.randomAccess(index)
}

type mpFragment struct {
	base, cursor uint64
	width        uint32
	empty        bool
}

func pop32(p *[]byte) (uint32, bool) {
	if len(*p) < 4 {
		return 0, false
	}
	n := be.Uint32(*p)
	*p = (*p)[4:]
	return n, true
}

func (r *mpReader) tfhd(x, m mpBox, prior uint64) (mpFragment, bool) {
	var f mpFragment
	p := r.table(x, 8)
	if p == nil {
		return f, false
	}
	flags := be.Uint32(p)
	if flags & ^uint32(0x3003b) != 0 || flags&0x20001 == 0x20001 {
		return f, false
	}
	track, ok := r.tracks[be.Uint32(p[4:])]
	if !ok || track.defaults == nil {
		return f, false
	}
	f.empty = flags&0x10000 != 0
	f.width = track.defaults.size
	f.base = prior
	p = p[8:]
	if flags&1 != 0 {
		if len(p) < 8 {
			return f, false
		}
		f.base = be.Uint64(p)
		p = p[8:]
	} else if flags&0x20000 != 0 {
		f.base = uint64(m.start)
	}
	if f.base > uint64(r.limit) {
		return f, false
	}
	f.cursor = f.base
	if flags&2 != 0 {
		v, ok := pop32(&p)
		if !ok || v == 0 || v > track.entries {
			return f, false
		}
	}
	if flags&8 != 0 {
		if _, ok := pop32(&p); !ok {
			return f, false
		}
	}
	if flags&16 != 0 {
		if f.width, ok = pop32(&p); !ok {
			return f, false
		}
	}
	if flags&32 != 0 {
		if _, ok := pop32(&p); !ok {
			return f, false
		}
	}
	return f, len(p) == 0
}

func (r *mpReader) traf(t, m mpBox, prior uint64) (uint64, bool) {
	var f mpFragment
	var header, time bool
	var runs int
	ok := r.children(t, func(x mpBox) bool {
		switch x.kind {
		case "tfhd":
			if header {
				return false
			}
			f, header = r.tfhd(x, m, prior)
			return header
		case "tfdt":
			if time || !header {
				return false
			}
			time = true
			p := r.head(x, 4)
			return p != nil && (be.Uint32(p) == 0 && x.size() == 8 || be.Uint32(p) == 1<<24 && x.size() == 12)
		case "trun":
			if !header || f.empty || !r.run(x, &f) {
				return false
			}
			runs++
		}
		return true
	})
	return f.cursor, ok && header && (runs > 0 || f.empty)
}

func (r *mpReader) run(x mpBox, f *mpFragment) bool {
	p := r.table(x, 8)
	if p == nil {
		return false
	}
	flags, n := be.Uint32(p), be.Uint32(p[4:])
	if flags & ^uint32(0x01000f05) != 0 || flags&0x404 == 0x404 || n == 0 || !r.addSamples(n) {
		return false
	}
	p = p[8:]
	if flags&1 != 0 {
		v, ok := pop32(&p)
		if !ok {
			return false
		}
		delta := int64(int32(v))
		if delta > 0 && f.base > math.MaxInt64-uint64(delta) || delta < 0 && uint64(-delta) > f.base {
			return false
		}
		f.cursor = uint64(int64(f.base) + delta)
	}
	if flags&4 != 0 {
		if _, ok := pop32(&p); !ok {
			return false
		}
	}
	step := 0
	for mask := uint32(0x100); mask <= 0x800; mask <<= 1 {
		if flags&mask != 0 {
			step += 4
		}
	}
	if uint64(len(p)) != uint64(n)*uint64(step) {
		return false
	}
	total := uint64(n) * uint64(f.width)
	if flags&0x200 != 0 {
		offset := 0
		if flags&0x100 != 0 {
			offset = 4
		}
		total = 0
		for len(p) > 0 {
			total += uint64(be.Uint32(p[offset:]))
			p = p[step:]
		}
	}
	if total == 0 || !r.reference(f.cursor, total) {
		return false
	}
	f.cursor += total
	return true
}

func (r *mpReader) randomAccess(index mpBox) bool {
	if index.start < r.moofs[len(r.moofs)-1].end {
		return false
	}
	tail := false
	ok := r.children(index, func(x mpBox) bool {
		if x.kind == "mfro" {
			b := r.head(x, 8)
			if tail || b == nil || x.end != index.end || x.size() != 8 || be.Uint32(b) != 0 || int64(be.Uint32(b[4:])) != index.end-index.start {
				return false
			}
			tail = true
		}
		if x.kind != "tfra" {
			return true
		}
		p := r.table(x, 16)
		if p == nil || be.Uint32(p)&^uint32(1<<24) != 0 {
			return false
		}
		if _, ok := r.tracks[be.Uint32(p[4:])]; !ok {
			return false
		}
		lengths := be.Uint32(p[8:])
		if lengths > 63 {
			return false
		}
		width := 4
		if p[0] == 1 {
			width = 8
		}
		step := width*2 + 3 + int((lengths&3)+((lengths>>2)&3)+(lengths>>4))
		n := be.Uint32(p[12:])
		p = p[16:]
		if uint64(n)*uint64(step) != uint64(len(p)) {
			return false
		}
		for len(p) > 0 {
			at := uint64(be.Uint32(p[width:]))
			if width == 8 {
				at = be.Uint64(p[width:])
			}
			if at > math.MaxInt64 || !r.fragments[int64(at)] {
				return false
			}
			p = p[step:]
		}
		return true
	})
	return ok && tail
}
