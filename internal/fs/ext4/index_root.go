package ext4

// Check the active index root separately from leaf tails. Converting an
// existing directory can leave a leaf trailer directly under a valid dx
// checksum. Index metadata is never a directory row or row padding.
func (d *disk) validIndexRoot(b []byte, in inode, up uint32) bool {
	if int64(len(b)) != d.block || d.block < 1024 || in.flags&0x1000 == 0 || in.size <= d.block || in.size%d.block != 0 {
		return false
	}
	id, parent, ok := (&dirSurvey{d: d}).dots(b)
	if !ok || id != in.num || parent != up || int(u16(b, 16)) != len(b)-12 || !directoryIndex(b, in.seed, d.metadata) {
		return false
	}
	count := int(u16(b, 34))
	pages := in.size / d.block
	if b[30] == 0 && int64(count) != pages-1 {
		return false
	}
	seen := make(map[uint32]bool, count)
	for i := 0; i < count; i++ {
		page := u32(b, 36+8*i)
		if page == 0 || page>>28 != 0 || int64(page) >= pages || seen[page] {
			return false
		}
		seen[page] = true
	}
	return true
}
