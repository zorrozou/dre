package contracts

// InodeMap describes counters in a record. No member span in this report
// authorizes content reads. A residual entry can never be a delivery run.
type InodeMap struct {
	State    string          `json:"state"`
	Header   *InodeMapHeader `json:"header,omitempty"`
	Slots    []InodeSlot     `json:"slots,omitempty"`
	Pointers []InodePointer  `json:"pointers,omitempty"`
}
type InodeMapHeader struct {
	Entries    uint16 `json:"entries"`
	Capacity   uint16 `json:"capacity"`
	Depth      uint16 `json:"depth"`
	Generation uint32 `json:"generation"`
}
type InodeSlot struct {
	Offset    int     `json:"record_offset"`
	State     string  `json:"state"`
	Logical   uint32  `json:"logical"`
	Physical  uint64  `json:"physical"`
	Length    *uint16 `json:"length_raw,omitempty"`
	Blocks    *uint16 `json:"blocks,omitempty"`
	Unwritten bool    `json:"unwritten,omitempty"`
	Unused    *uint16 `json:"index_unused,omitempty"`
}

// DecodedLength returns the logical block count followed by the unwritten bit.
// Exactly 32768 denotes the largest written run.
func DecodedLength(raw uint16) (uint16, bool) {
	if raw > 32768 {
		return raw - 32768, true
	}
	return raw, false
}
func (h InodeMapHeader) Valid() bool {
	return h.Capacity >= 1 && h.Capacity <= 4 && h.Entries <= h.Capacity && h.Depth <= 5
}

// ClassifySlots checks only this bounded root. Never follows a pointer.
// It distinguishes declarations from evidence left outside the current count.
// The caller must supply exactly four typed entries for an accepted root.
func (m *InodeMap) ClassifySlots(blocks uint64) bool {
	h := m.Header
	if m.Pointers != nil || h == nil || !h.Valid() || len(m.Slots) != 4 || blocks == 0 {
		return false
	}
	m.State = "root"
	if h.Entries == 0 && h.Depth > 0 {
		m.State = "conflict"
	}
	var next uint64
	for i := range m.Slots {
		s := &m.Slots[i]
		if s.Offset != 52+i*12 || s.Physical >= 1<<48 {
			return false
		}
		count := uint64(1)
		zero := s.Logical == 0 && s.Physical == 0
		if h.Depth == 0 {
			if s.Length == nil || s.Blocks == nil || s.Unused != nil {
				return false
			}
			n, unwritten := DecodedLength(*s.Length)
			if *s.Blocks != n || s.Unwritten != unwritten {
				return false
			}
			count = uint64(n)
			zero = zero && n == 0
		} else {
			if s.Length != nil || s.Blocks != nil || s.Unwritten || s.Unused == nil {
				return false
			}
			zero = zero && *s.Unused == 0
		}
		start := uint64(s.Logical)
		bounded := count > 0 && start+count <= 1<<32 && s.Physical > 0 && s.Physical < blocks && count <= blocks-s.Physical
		if i >= int(h.Entries) {
			switch {
			case zero:
				s.State = "empty"
			case s.Logical != 0 && s.Physical == 0 && ((h.Depth == 0 && count == 0) || (h.Depth != 0 && *s.Unused == 0)):
				s.State = "logical_only"
			case !bounded:
				s.State = "residual_unbounded"
			default:
				s.State = "residual"
			}
			continue
		}
		// A tree cannot describe two different runs using the same blocks.
		for j := 0; j < i; j++ {
			prev := &m.Slots[j]
			length := uint64(1)
			if prev.Blocks != nil {
				length = uint64(*prev.Blocks)
			}
			if count > 0 && length > 0 && prev.Physical < s.Physical+count && s.Physical < prev.Physical+length {
				prev.State = "invalid"
				bounded = false
			}
		}
		if !bounded || start < next {
			s.State = "invalid"
			m.State = "conflict"
		} else {
			s.State = "declared"
		}
		if start+count > next {
			next = start + count
		}
	}
	return true
}

func (m *InodeMap) Partial() bool {
	return m.State != "root" && m.State != "inline" && m.State != "pointers"
}
