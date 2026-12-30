package ext4

import f "github.com/zorrozou/dre/pkg/fsdriver"

type indexRole uint8

const (
	unindexed indexRole = iota
	indexUnverified
	indexRoot
	indexNode
	indexLeaf
)

// Both kinds of dx blocks cover only the live entries, then the stored
// reserved word and a zero checksum. Padding is not directory slack.
func indexChecksum(b []byte, end int, seed uint32) bool {
	var zeros [4]byte
	sum := rawCRC(seed, b[:end])
	sum = rawCRC(sum, b[len(b)-8:len(b)-4])
	return rawCRC(sum, zeros[:]) == u32(b, len(b)-4)
}

func (d *disk) nodeCount(b []byte, seed uint32) int {
	if int64(len(b)) != d.block || d.block < 1024 || u32(b, 0) != 0 || u16(b, 6) != 0 {
		return 0
	}
	if _, n, _, ok := d.entry(b); !ok || n != len(b) {
		return 0
	}
	limit := (len(b) - 8) / 8
	if d.metadata {
		limit--
	}
	count := int(u16(b, 10))
	if int(u16(b, 8)) != limit || count < 1 || count > limit || d.metadata && !indexChecksum(b, 8+count*8, seed) {
		return 0
	}
	return count
}

// Prove the complete logical shape before collecting any active name.
// The first key in each child is implicit. Carry both bounds from its
// parent, allowing equal keys for continued hash collisions. Only read
// index blocks here. A missing leaf is local to the leaf pass.
func (d *disk) indexLayout(b []byte, in inode, up uint32, read func(uint32) ([]byte, error)) ([]indexRole, error) {
	if in.size > 256<<20 || !d.validIndexRoot(b, in, up) || b[30] == 2 && !d.largeDir {
		return nil, f.ErrCorrupt
	}
	roles := make([]indexRole, in.size/d.block)
	roles[0] = indexRoot
	var walk func([]byte, int, int, byte, uint64, uint64) error
	walk = func(p []byte, start, count int, depth byte, low, high uint64) error {
		for i := 0; i < count; i++ {
			off := start + 8*i
			stop := high
			if i+1 < count {
				stop = uint64(u32(p, off+8))
				if stop < low || stop > high {
					return f.ErrCorrupt
				}
			}
			child := u32(p, off+4)
			if child == 0 || child>>28 != 0 || uint64(child) >= uint64(len(roles)) || roles[child] != unindexed {
				return f.ErrCorrupt
			}
			if depth == 0 {
				roles[child] = indexLeaf
			} else {
				roles[child] = indexNode
				node, e := read(child)
				if e != nil {
					return e
				}
				entries := d.nodeCount(node, in.seed)
				if entries == 0 {
					return f.ErrCorrupt
				}
				if e := walk(node, 8, entries, depth-1, low, stop); e != nil {
					return e
				}
			}
			low = stop
		}
		return nil
	}
	if e := walk(b, 32, int(u16(b, 34)), b[30], 0, 1<<32); e != nil {
		return nil, e
	}
	for _, r := range roles {
		if r == unindexed {
			return nil, f.ErrCorrupt
		}
	}
	return roles, nil
}

// Keep reservations even if a later node is missing. An invalid subtree
// cannot supply active names via inspection or historical leaf hints.
func (s *scanner) markIndex(runs []f.Run, roles []indexRole) {
	for _, r := range runs {
		if r.State != f.Data {
			continue
		}
		for off := int64(0); off+s.d.block <= r.Length; off += s.d.block {
			i := (r.Offset + off) / s.d.block
			if i < 0 || i >= int64(len(roles)) {
				continue
			}
			block := uint64((r.Physical + off) / s.d.block)
			loc := s.directories[block]
			loc.index = roles[i]
			s.directories[block] = loc
		}
	}
}
