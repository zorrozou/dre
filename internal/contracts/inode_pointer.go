package contracts

// InodePointer reports a single 32-bit word in the authorized record.
// Level zero addresses one data block. Higher levels address index
// blocks only. Capacity describes a logical window, never an observed
// run length or evidence that any descendant exists.
type InodePointer struct {
	Offset   int    `json:"record_offset"`
	Level    uint8  `json:"level"`
	Logical  uint64 `json:"logical"`
	Capacity uint64 `json:"capacity"`
	Physical uint32 `json:"physical"`
	State    string `json:"state"`
}

// Classic pointer decoding is deliberately limited to plain records on
// volumes without extent or inline-data support. Clearing an inode flag
// on a modern volume must never reinterpret inline bytes as addresses.
func (g *InodeGeometry) CanInspectPointers(fields *InodeFields) bool {
	return g != nil && g.ClassicPointers && g.CreatorOS != nil && *g.CreatorOS == 0 &&
		g.InodeSize >= 128 && fields != nil &&
		(fields.Kind == "file" && fields.Flags == 0 || fields.Kind == "directory" && fields.Flags&^uint32(0x1000) == 0)
}

// ClassifyPointers computes all derived fields from the 15 observations.
// It does not fetch any of the referenced blocks. Never infer sparse
// data from a zero in a record that may have been cleared on deletion.
func (m *InodeMap) ClassifyPointers(g *InodeGeometry, row *InodeObservation) bool {
	if row == nil || row.Number == 0 || row.Descriptor == nil || row.BitmapByte == nil || row.Record == nil {
		return false
	}
	fields := row.Fields
	if m == nil || m.Header != nil || m.Slots != nil || len(m.Pointers) != 15 ||
		!g.CanInspectPointers(fields) || fields.Size < 0 || g.Blocks <= 0 || g.BlockSize < 1024 || g.BlockSize > 65536 || g.BlockSize&(g.BlockSize-1) != 0 {
		return false
	}
	if g.InodesPerGroup < 1 || g.InodesPerGroup > 8*g.BlockSize || g.InodeSize > g.BlockSize {
		return false
	}
	// Reject collisions that can be established from the inspection
	// itself. The locations of other metadata and payloads are unknown.
	index := int64((row.Number - 1) % uint64(g.InodesPerGroup))
	delta := index * g.InodeSize
	if row.Record.Offset < delta || (row.Record.Offset-delta)%g.BlockSize != 0 {
		return false
	}
	table := (row.Record.Offset - delta) / g.BlockSize
	width := (g.InodesPerGroup*g.InodeSize-1)/g.BlockSize + 1
	metadata := func(p int64) bool {
		return p == g.Superblock.Offset/g.BlockSize || p == row.Descriptor.Offset/g.BlockSize ||
			p == row.BitmapByte.Offset/g.BlockSize || p >= table && p-table < width
	}
	return m.classifyAddresses(g, fields, metadata)
}

// ClassifyDetachedPointers checks only declarations in supplied bytes.
// No table or bitmap was observed. Apart from the known primary header,
// physical collisions with volume metadata remain unresolved.
func (m *InodeMap) ClassifyDetachedPointers(g *InodeGeometry, fields *InodeFields) bool {
	if m == nil || m.Header != nil || m.Slots != nil || len(m.Pointers) != 15 ||
		!g.CanInspectPointers(fields) || fields.Size < 0 || g.Blocks <= 0 || g.BlockSize < 1024 || g.BlockSize > 65536 ||
		g.BlockSize&(g.BlockSize-1) != 0 || g.InodeSize > g.BlockSize {
		return false
	}
	return m.classifyAddresses(g, fields, func(p int64) bool { return p == 1024/g.BlockSize })
}

func (m *InodeMap) classifyAddresses(g *InodeGeometry, fields *InodeFields, metadata func(int64) bool) bool {
	per := uint64(g.BlockSize / 4)
	size := uint64(0)
	if fields.Size > 0 {
		size = 1 + uint64((fields.Size-1)/g.BlockSize)
	}
	m.State = "pointers"
	next, n := uint64(0), uint64(1)
	for i := range m.Pointers {
		s := &m.Pointers[i]
		level := uint8(0)
		if i >= 12 {
			level = uint8(i - 11)
			n *= per
		}
		s.Offset, s.Level, s.Logical, s.Capacity = 40+4*i, level, next, n
		next += n
		if s.Physical == 0 {
			s.State = "empty"
			continue
		}
		switch {
		case int64(s.Physical) >= g.Blocks || metadata(int64(s.Physical)):
			s.State = "invalid"
			m.State = "conflict"
		case fields.Links == 0:
			s.State = "residual"
		case s.Logical >= size:
			s.State = "outside_size"
			m.State = "conflict"
		default:
			s.State = "declared"
		}
		for j := 0; j < i; j++ {
			prior := &m.Pointers[j]
			if prior.Physical == s.Physical {
				prior.State, s.State = "invalid", "invalid"
				m.State = "conflict"
			}
		}
	}
	if size > min(next, uint64(1)<<32) {
		m.State = "conflict"
	}
	return true
}
