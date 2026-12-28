package binary

import (
	"bytes"
	"math"
	"unicode/utf8"
)

type mkvTrack struct {
	uid  uint64
	lace bool
}

type mkvReader struct {
	ebReader
	tracks               map[uint64]mkvTrack
	ids                  map[uint64]bool
	seenInfo, seenTracks bool
	doc                  string
}

func (r *mkvReader) text(el ebElement, cap int64, ascii bool) (string, bool) {
	if el.size() < 1 || el.size() > cap {
		return "", false
	}
	b := r.bytes(el.data, el.size())
	b = bytes.TrimRight(b, "\x00")
	if len(b) == 0 || !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 {
		return "", false
	}
	if ascii {
		for _, c := range b {
			if c < 32 || c > 126 {
				return "", false
			}
		}
	}
	return string(b), true
}

func (r *mkvReader) header(el ebElement) bool {
	if el.id != ebHeader || el.size() > 4096 {
		return false
	}
	seen := map[uint32]bool{}
	maxSize, version, readVersion := uint64(8), uint64(1), uint64(1)
	valid := r.children(el, func(x ebElement) bool {
		if seen[x.id] {
			return false
		}
		seen[x.id] = true
		if x.id == 0x4282 {
			var ok bool
			r.doc, ok = r.text(x, 32, true)
			return ok && (r.doc == "matroska" || r.doc == "webm")
		}
		v, ok := r.number(x)
		if !ok || v == 0 {
			return false
		}
		switch x.id {
		case 0x4286, 0x42f7:
			return v == 1
		case 0x42f2:
			return v == 4
		case 0x42f3:
			maxSize = v
			return v <= 8
		case 0x4287:
			version = v
		case 0x4285:
			readVersion = v
		default:
			return r.stop("unsupported EBML header field")
		}
		return true
	})
	if !valid || r.doc == "" || version < readVersion || readVersion > 4 {
		return false
	}
	r.maxSizeWidth = int(maxSize)
	return true
}

func (r *mkvReader) info(el ebElement) bool {
	var mux, writer, scale, duration bool
	ok := r.children(el, func(x ebElement) bool {
		switch x.id {
		case 0x4d80, 0x5741:
			if _, ok := r.text(x, 4096, false); !ok {
				return false
			}
			if x.id == 0x4d80 {
				if mux {
					return false
				}
				mux = true
			} else {
				if writer {
					return false
				}
				writer = true
			}
		case 0x2ad7b1:
			n, ok := r.number(x)
			if scale || !ok || n == 0 {
				return false
			}
			scale = true
		case 0x4489:
			if duration || x.size() != 4 && x.size() != 8 {
				return false
			}
			b := r.bytes(x.data, x.size())
			if b == nil {
				return false
			}
			var value float64
			if len(b) == 4 {
				value = float64(math.Float32frombits(be.Uint32(b)))
			} else {
				value = math.Float64frombits(be.Uint64(b))
			}
			if !(value > 0) || math.IsInf(value, 0) {
				return false
			}
			duration = true
		}
		return true
	})
	return ok && mux && writer
}

func (r *mkvReader) track(el ebElement) bool {
	if el.id != 0xae || len(r.tracks) >= 4096 {
		return false
	}
	t := mkvTrack{lace: true}
	var num, kind uint64
	var codec string
	var lace bool
	ok := r.children(el, func(x ebElement) bool {
		switch x.id {
		case 0xd7, 0x73c5, 0x83, 0x9c:
			v, ok := r.number(x)
			if !ok || x.id != 0x9c && v == 0 {
				return false
			}
			switch x.id {
			case 0xd7:
				if num != 0 || v > ebMax(8) {
					return false
				}
				num = v
			case 0x73c5:
				if t.uid != 0 {
					return false
				}
				t.uid = v
			case 0x83:
				if kind != 0 {
					return false
				}
				kind = v
			case 0x9c:
				if lace || v > 1 {
					return false
				}
				t.lace, lace = v != 0, true
			}
		case 0x86:
			if codec != "" {
				return false
			}
			var ok bool
			codec, ok = r.text(x, 256, true)
			return ok
		}
		return true
	})
	if !ok || num == 0 || t.uid == 0 || r.ids[t.uid] || r.tracks[num].uid != 0 || codec == "" {
		return false
	}
	switch kind {
	case 1, 2, 17:
		want := byte('S')
		if kind == 1 {
			want = 'V'
		} else if kind == 2 {
			want = 'A'
		}
		if len(codec) < 3 || codec[0] != want || codec[1] != '_' {
			return false
		}
	case 3, 16, 18, 32, 33:
	default:
		return r.stop("unsupported Matroska track type")
	}
	r.tracks[num] = t
	r.ids[t.uid] = true
	return true
}

// RFC 9559 section 10.3. The final frame uses the exact remainder.
// Check sums as they grow instead of allocating frame-size arrays.
func (r *mkvReader) block(el ebElement) bool {
	pos := el.data
	track, _, ok := r.vint(&pos, el.end, 8, false)
	t, exists := r.tracks[track]
	if !ok || !exists || el.end-pos < 4 {
		return false
	}
	b := r.bytes(pos, 3)
	if b == nil {
		return false
	}
	pos += 3
	flags := b[2]
	if flags&0x70 != 0 || el.id == 0xa1 && flags&0x81 != 0 {
		return false
	}
	lace := (flags >> 1) & 3
	if lace == 0 {
		return true
	}
	if !t.lace {
		return false
	}
	count := r.bytes(pos, 1)
	if count == nil || count[0] == 0 {
		return false
	}
	pos++
	n := int(count[0]) + 1
	if lace == 2 {
		return el.end-pos >= int64(n) && (el.end-pos)%int64(n) == 0
	}
	var used, previous int64
	for i := 0; i < n-1; i++ {
		var size int64
		if lace == 1 {
			for {
				if pos >= el.end {
					return false
				}
				if pos-el.data >= 65536 {
					return r.stop("Xiph lacing header limit")
				}
				b := r.bytes(pos, 1)
				if b == nil {
					return false
				}
				pos++
				size += int64(b[0])
				if b[0] != 255 {
					break
				}
			}
		} else {
			value, width, ok := r.vint(&pos, el.end, 8, false)
			if !ok {
				return false
			}
			size = int64(value)
			if i != 0 {
				size = previous + (size - int64(ebMax(width)>>1))
			}
			previous = size
		}
		if size <= 0 || size >= el.end-pos-used {
			return false
		}
		used += size
	}
	return used < el.end-pos
}

func (r *mkvReader) blockGroup(el ebElement) bool {
	have := false
	ok := r.children(el, func(child ebElement) bool {
		if child.id == 0xa1 {
			if have || !r.block(child) {
				return false
			}
			have = true
		}
		return true
	})
	return ok && have
}

func mkvTop(id uint32) bool {
	switch id {
	case ebCluster, ebInfo, ebTracks, ebSeekHead, ebCues, ebTags, ebAttachments, ebChapters:
		return true
	}
	return false
}

func (r *mkvReader) cluster(el ebElement) (int64, bool) {
	var clock, data bool
	var crc ebElement
	pos := el.data
	for pos < el.end {
		if el.open {
			peek := pos
			id, _, ok := r.vint(&peek, el.end, 4, true)
			if !ok {
				return 0, false
			}
			if mkvTop(uint32(id)) {
				break
			}
		}
		x, ok := r.element(pos, el.end, false)
		if !ok || x.open {
			return 0, false
		}
		switch x.id {
		case ebCRC:
			if pos != el.data {
				return 0, false
			}
			crc = x
		case ebVoid, 0xa7, 0xab, 0x5854:
		case 0xe7:
			if _, ok := r.number(x); !ok || clock {
				return 0, false
			}
			clock = true
		case 0xa3, 0xa0:
			if x.id == 0xa3 && !r.block(x) || x.id == 0xa0 && !r.blockGroup(x) {
				return 0, false
			}
			data = true
		default:
			return 0, r.stop("unsupported Matroska Cluster element")
		}
		pos = x.end
	}
	return pos, clock && data && r.crc(crc, pos)
}
