package ext4

import f "github.com/zorrozou/dre/pkg/fsdriver"

var _ f.InodeMapInspector = Driver{}

func (Driver) SupportsInodeMap() bool { return true }

func (d *disk) inspectRoot(b []byte, flags uint32) *f.InodeMap {
	m := &f.InodeMap{State: "unsupported"}
	switch {
	case flags&inlineFlag != 0:
		if flags&extentFlag == 0 && d.inlineData {
			m.State = "inline"
		}
		return m
	case flags&extentFlag == 0 || !d.extentMaps:
		return m
	}
	m = rootWords(b)
	if m.Header != nil && !m.ClassifySlots(uint64(d.blocks)) {
		return &f.InodeMap{State: "invalid_header"}
	}
	return m
}

// rootWords decodes the four bounded slots without accepting any address.
// Only an inspected volume may classify these words against its geometry.
func rootWords(b []byte) *f.InodeMap {
	m := &f.InodeMap{}
	h := &f.InodeMapHeader{Entries: u16(b, 42), Capacity: u16(b, 44), Depth: u16(b, 46), Generation: u32(b, 48)}
	if u16(b, 40) != 0xf30a || !h.Valid() {
		m.State = "invalid_header"
		return m
	}
	m.Header = h
	for off := 52; off < 100; off += 12 {
		s := f.InodeSlot{Offset: off, Logical: u32(b, off)}
		if h.Depth == 0 {
			raw := u16(b, off+4)
			n, unwritten := f.DecodeExtentLength(raw)
			s.Length = &raw
			s.Blocks = &n
			s.Unwritten = unwritten
			s.Physical = uint64(u32(b, off+8)) | uint64(u16(b, off+6))<<32
		} else {
			reserved := u16(b, off+10)
			s.Unused = &reserved
			s.Physical = uint64(u32(b, off+4)) | uint64(u16(b, off+8))<<32
		}
		m.Slots = append(m.Slots, s)
	}
	return m
}
