package binary

// Movie-level declarations. Only store the offsets of boxes the reader
// needs. Do not descend into unrelated metadata or codec-private data.

func (r *mpReader) fields(parent mpBox, wanted ...string) (map[string]mpBox, bool) {
	out := make(map[string]mpBox)
	ok := r.children(parent, func(x mpBox) bool {
		for _, kind := range wanted {
			if x.kind == kind {
				if _, dup := out[kind]; dup {
					return false
				}
				out[kind] = x
				break
			}
		}
		return true
	})
	return out, ok
}

func (r *mpReader) field(x mpBox, minimum int64) uint32 {
	// The time scale in mvhd/mdhd and the ID in tkhd follow two times.
	p := r.head(x, 16)
	if p == nil || p[0] > 1 {
		return 0
	}
	if p[0] == 1 {
		minimum += 12
		p = r.head(x, 24)
		if p == nil {
			return 0
		}
	}
	if x.size() < minimum {
		return 0
	}
	return be.Uint32(p[len(p)-4:])
}

func (r *mpReader) movie(x mpBox) bool {
	var header, ext mpBox
	var tracks []mpBox
	if !r.children(x, func(b mpBox) bool {
		switch b.kind {
		case "mvhd":
			if header.kind != "" {
				return false
			}
			header = b
		case "mvex":
			if ext.kind != "" {
				return false
			}
			ext = b
		case "trak":
			if len(tracks) >= 4096 {
				return r.stop("MP4 track limit")
			}
			tracks = append(tracks, b)
		}
		return true
	}) || r.field(header, 100) == 0 || len(tracks) == 0 {
		return false
	}
	r.hasMovieExt = ext.kind != ""
	for _, t := range tracks {
		if !r.track(t) {
			return false
		}
	}
	if !r.hasMovieExt {
		return true
	}
	return r.children(ext, func(b mpBox) bool {
		if b.kind != "trex" {
			return true
		}
		p := r.head(b, 24)
		if b.size() != 24 || p == nil || be.Uint32(p) != 0 {
			return false
		}
		id, desc := be.Uint32(p[4:]), be.Uint32(p[8:])
		track, ok := r.tracks[id]
		if !ok || track.defaults != nil || desc == 0 || desc > track.entries {
			return false
		}
		track.defaults = &mpDefault{desc: desc, size: be.Uint32(p[16:])}
		r.tracks[id] = track
		return true
	})
}

func (r *mpReader) track(x mpBox) bool {
	t, ok := r.fields(x, "tkhd", "mdia")
	if !ok {
		return false
	}
	id := r.field(t["tkhd"], 84)
	if _, dup := r.tracks[id]; id == 0 || dup {
		return false
	}
	md, ok := r.fields(t["mdia"], "mdhd", "hdlr", "minf")
	if !ok || r.field(md["mdhd"], 24) == 0 {
		return false
	}
	h := r.head(md["hdlr"], 12)
	if h == nil || !mpPrintable(h[8:12]) {
		return false
	}
	m, ok := r.fields(md["minf"], "dinf", "stbl")
	if !ok {
		return false
	}
	d, ok := r.fields(m["dinf"], "dref")
	if !ok {
		return false
	}
	entries := r.localReferences(d["dref"])
	if entries == 0 {
		return false
	}
	s, ok := r.fields(m["stbl"], "stsd", "stts", "ctts", "stsc", "stco", "co64", "stsz", "stz2", "stss")
	if !ok {
		return false
	}
	descriptions := r.descriptions(s["stsd"], entries)
	if descriptions == 0 || !r.chunks(s, descriptions) {
		return false
	}
	r.tracks[id] = mpTrack{entries: descriptions}
	return true
}

func (r *mpReader) entries(b mpBox, fn func(mpBox) bool) uint32 {
	p := r.head(b, 8)
	if p == nil || be.Uint32(p) != 0 {
		return 0
	}
	n := be.Uint32(p[4:])
	if n == 0 || n > 65535 {
		return 0
	}
	b.data += 8
	var seen uint32
	ok := r.children(b, func(e mpBox) bool { seen++; return seen <= n && fn(e) })
	if !ok || seen != n {
		return 0
	}
	return n
}

func (r *mpReader) localReferences(x mpBox) uint32 {
	return r.entries(x, func(e mpBox) bool {
		if e.kind != "url " && e.kind != "alis" {
			return r.stop("unsupported MP4 data reference")
		}
		p := r.head(e, 4)
		if p == nil {
			return false
		}
		if be.Uint32(p) != 1 || e.kind == "url " && e.size() != 4 {
			return r.stop("non-local or unsupported MP4 data reference")
		}
		return true
	})
}

func (r *mpReader) descriptions(x mpBox, refs uint32) uint32 {
	return r.entries(x, func(e mpBox) bool {
		p := r.head(e, 8)
		if p == nil {
			return false
		}
		n := uint32(be.Uint16(p[6:]))
		return n > 0 && n <= refs
	})
}

// A constant-size table can represent billions of audio samples in
// twelve bytes. Keep that case arithmetic; never allocate by its count.
type mpSizes struct {
	length, constant uint32
	bits             byte
	data             []byte
}

func (r *mpReader) sizes(b mpBox) (mpSizes, bool) {
	var t mpSizes
	h := r.table(b, 12)
	if h == nil || be.Uint32(h) != 0 {
		return t, false
	}
	t.length = be.Uint32(h[8:])
	if b.kind == "stsz" {
		t.constant = be.Uint32(h[4:])
		if t.constant != 0 {
			return t, len(h) == 12
		}
		t.bits = 32
	} else {
		t.bits = h[7]
		if be.Uint32(h[4:]) != uint32(t.bits) || t.bits != 4 && t.bits != 8 && t.bits != 16 {
			return t, false
		}
	}
	t.data = h[12:]
	return t, uint64(len(t.data)) == (uint64(t.length)*uint64(t.bits)+7)/8
}

func (t mpSizes) sum(start, count uint32) uint64 {
	if t.constant != 0 {
		return uint64(t.constant) * uint64(count)
	}
	var total uint64
	for i := start; i < start+count; i++ {
		switch t.bits {
		case 32:
			total += uint64(be.Uint32(t.data[4*i:]))
		case 16:
			total += uint64(be.Uint16(t.data[2*i:]))
		case 8:
			total += uint64(t.data[i])
		case 4:
			total += uint64(t.data[i/2] >> (4 * (1 - i%2)) & 15)
		}
	}
	return total
}

func (r *mpReader) rows(x mpBox, width int) ([]byte, bool) {
	h := r.table(x, 8)
	if h == nil || be.Uint32(h) != 0 && (x.kind != "ctts" || be.Uint32(h) != 1<<24) {
		return nil, false
	}
	n := be.Uint32(h[4:])
	return h[8:], uint64(n)*uint64(width) == uint64(len(h)-8)
}

func (r *mpReader) times(x mpBox, total uint32) bool {
	rows, ok := r.rows(x, 8)
	if !ok {
		return false
	}
	for len(rows) > 0 {
		n := be.Uint32(rows)
		if n == 0 || n > total {
			return false
		}
		total -= n
		rows = rows[8:]
	}
	return total == 0
}

func (r *mpReader) chunks(s map[string]mpBox, descriptions uint32) bool {
	size, compact := s["stsz"], s["stz2"]
	offset, wide := s["stco"], s["co64"]
	if (size.kind == "") == (compact.kind == "") || (offset.kind == "") == (wide.kind == "") {
		return false
	}
	if size.kind == "" {
		size = compact
	}
	w := 4
	if offset.kind == "" {
		offset = wide
		w = 8
	}
	sizes, ok := r.sizes(size)
	if !ok || !r.addSamples(sizes.length) || !r.times(s["stts"], sizes.length) {
		return false
	}
	if ctts := s["ctts"]; ctts.kind != "" && !r.times(ctts, sizes.length) {
		return false
	}
	if sync := s["stss"]; sync.kind != "" {
		entries, ok := r.rows(sync, 4)
		if !ok {
			return false
		}
		var prev uint32
		for len(entries) > 0 {
			i := be.Uint32(entries)
			if i <= prev || i > sizes.length {
				return false
			}
			prev = i
			entries = entries[4:]
		}
	}
	starts, ok := r.rows(offset, w)
	if !ok {
		return false
	}
	mapping, ok := r.rows(s["stsc"], 12)
	if !ok {
		return false
	}
	if sizes.length == 0 {
		return r.hasMovieExt && len(starts) == 0 && len(mapping) == 0
	}
	if len(starts) == 0 || len(mapping) == 0 || be.Uint32(mapping) != 1 {
		return false
	}
	var index, per uint32
	for i := uint32(1); len(starts) > 0; i++ {
		if i%4096 == 0 && r.ctx.Err() != nil {
			return false
		}
		if len(mapping) > 0 && be.Uint32(mapping) == i {
			per = be.Uint32(mapping[4:])
			desc := be.Uint32(mapping[8:])
			if per == 0 || desc == 0 || desc > descriptions {
				return false
			}
			mapping = mapping[12:]
			if len(mapping) > 0 && be.Uint32(mapping) <= i {
				return false
			}
		}
		if per > sizes.length-index {
			return false
		}
		pos := uint64(be.Uint32(starts))
		if w == 8 {
			pos = be.Uint64(starts)
		}
		if !r.reference(pos, sizes.sum(index, per)) {
			return false
		}
		index += per
		starts = starts[w:]
	}
	return index == sizes.length && len(mapping) == 0
}
