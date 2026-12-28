package binary

import "bytes"

// Frame fields use the MPEG Audio Layer III bit allocation. Version 2
// has 576 rather than 1152 samples, and a different bitrate table.
type mp3Header struct {
	length, side, offset int64
	rate, channels       int
	crc, low             bool
}

func layer3(b []byte) (mp3Header, bool) {
	var h mp3Header
	if len(b) < 4 || b[0] != 0xff || b[1]&0xe6 != 0xe2 || b[3]&3 == 2 {
		return h, false
	}
	version := b[1] >> 3 & 3
	bitrate := b[2] >> 4
	freq := b[2] >> 2 & 3
	if version == 1 || bitrate == 0 || bitrate == 15 || freq == 3 {
		return h, false
	}
	h.rate = [...]int{44100, 48000, 32000}[freq]
	h.low = version != 3
	h.channels = 2
	if b[3]>>6 == 3 {
		h.channels = 1
	}
	h.crc = b[1]&1 == 0
	h.offset = 4
	if h.crc {
		h.offset = 6
	}
	if !h.low {
		h.side = 32
		if h.channels == 1 {
			h.side = 17
		}
		kbps := [...]int{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320}[bitrate]
		h.length = int64(144000 * kbps / h.rate)
	} else {
		h.side = 17
		if h.channels == 1 {
			h.side = 9
		}
		h.rate /= 2
		if version == 0 {
			h.rate /= 2
		}
		kbps := [...]int{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160}[bitrate]
		h.length = int64(72000 * kbps / h.rate)
	}
	h.length += int64(b[2] >> 1 & 1)
	return h, h.length >= h.offset+h.side
}

func (h mp3Header) back(info []byte) int64 {
	if h.low {
		return int64(info[0])
	}
	return int64(be.Uint16(info) >> 7)
}

// MP3Header also accepts an ID3v2 prefix. For a bare stream, a frame
// borrowing from its predecessors cannot be the first standalone frame.
func MP3Header(b []byte) bool {
	if len(b) >= 4 && string(b[:3]) == "ID3" {
		return b[3] >= 2 && b[3] <= 4
	}
	h, ok := layer3(b)
	return ok && (int64(len(b)) < h.offset+2 || h.back(b[h.offset:]) == 0)
}

// CRC covers the last two header bytes and side information only.
// It is not a checksum of the compressed sound data.
func mp3CRC(tail, info []byte) uint16 {
	v := uint16(0xffff)
	for _, p := range [][]byte{tail, info} {
		for _, b := range p {
			v ^= uint16(b) << 8
			for range 8 {
				if v&0x8000 != 0 {
					v = v<<1 ^ 0x8005
				} else {
					v <<= 1
				}
			}
		}
	}
	return v
}

func (s scope) id3Length() (int64, bool, error) {
	b, ok, e := s.read(0, 10)
	if e != nil || !ok {
		return 0, false, e
	}
	version, flags := b[3], b[5]
	if version < 2 || version > 4 || b[4] == 255 || flags&byte(0xff>>version) != 0 {
		return 0, false, nil
	}
	if version == 2 && flags&0x40 != 0 {
		return 0, false, nil
	}
	n := int64(0)
	for _, v := range b[6:10] {
		if v > 127 {
			return 0, false, nil
		}
		n = n<<7 | int64(v)
	}
	if n > 16<<20 || n+10 > s.limit {
		return 0, false, nil
	}
	if flags&0x40 != 0 {
		if n < 4 {
			return 0, false, nil
		}
		ext, ok, e := s.read(10, 4)
		if e != nil || !ok {
			return 0, false, e
		}
		if version == 3 {
			x := int64(be.Uint32(ext))
			if x < 6 || x+4 > n {
				return 0, false, nil
			}
		} else {
			x := int64(0)
			for _, v := range ext {
				if v > 127 {
					return 0, false, nil
				}
				x = x<<7 | int64(v)
			}
			if x < 6 || x > n {
				return 0, false, nil
			}
		}
	}
	if flags&0x10 != 0 {
		footer, ok, e := s.read(10+n, 10)
		if e != nil || !ok || string(footer[:3]) != "3DI" || !bytes.Equal(b[3:], footer[3:]) {
			return 0, false, e
		}
		n += 10
	}
	return 10 + n, true, nil
}

type mp3Info struct {
	// Frames excludes the Xing/Info metadata frame. Bytes includes it.
	frames, total int64
	present       bool
}

func (s scope) mp3Index(pos int64, h mp3Header) (mp3Info, bool, error) {
	var x mp3Info
	// LAME can place the tag where a frame without the optional CRC
	// would end its side information. Also accept the full protected offset.
	for _, start := range []int64{4 + h.side, 6 + h.side} {
		if start > h.offset+h.side || start+4 > h.length || pos+start+4 > s.limit {
			continue
		}
		id, ok, e := s.read(pos+start, 4)
		if e != nil {
			return x, false, e
		}
		if !ok || string(id) != "Xing" && string(id) != "Info" {
			continue
		}
		x.present = true
		if start+8 > h.length {
			return x, false, nil
		}
		flags, ok, e := s.read(pos+start+4, 4)
		if e != nil || !ok {
			return x, false, e
		}
		f := be.Uint32(flags)
		if f&^uint32(15) != 0 {
			return x, false, nil
		}
		at := start + 8
		for i, width := range []int64{4, 4, 100, 4} {
			if f&(1<<i) == 0 {
				continue
			}
			if width > h.length-at {
				return x, false, nil
			}
			if i < 2 {
				data, ok, e := s.read(pos+at, 4)
				if e != nil || !ok {
					return x, false, e
				}
				value := int64(be.Uint32(data))
				if value == 0 {
					return x, false, nil
				}
				if i == 0 {
					x.frames = value
				} else {
					x.total = value
				}
			}
			at += width
		}
		return x, true, nil
	}
	return x, true, nil
}
