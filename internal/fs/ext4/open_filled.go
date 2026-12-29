package ext4

// One previously unwritten extent may have become written in place.
// Coalescing is allowed only across the converted extent, never across
// a hole, a physical discontinuity, or an unrelated pair of written runs.
func (m editLayout) fills(final editLayout) (editRun, bool) {
	if m.n < 2 || m.n > len(m.runs) || final.n < 1 || final.n > m.n || m.written() != m.n-1 || final.written() != final.n || m.blocks <= 0 || m.blocks != final.blocks || m.blocks > maxOrphanBlocks {
		return editRun{}, false
	}
	var filled editRun
	j := 0
	var total int64
	for _, out := range final.runs[:final.n] {
		if out.logical < 0 || out.logical > maxOrphanBlocks || out.start <= 0 || out.start >= 1<<48 || out.count <= 0 || out.count > m.blocks-total {
			return editRun{}, false
		}
		first := j
		var consumed int64
		converted := false
		for j < m.n && consumed < out.count {
			part := m.runs[j]
			if part.logical != out.logical+consumed || part.start != out.start+consumed || part.count <= 0 || part.count > out.count-consumed {
				return editRun{}, false
			}
			if m.reserved[j] {
				converted = true
				filled = part
			}
			consumed += part.count
			j++
		}
		total += consumed
		if consumed != out.count || first == j || j-first > 1 && !converted {
			return editRun{}, false
		}
	}
	if total != m.blocks || j != m.n || filled.count == 0 {
		return editRun{}, false
	}
	return filled, true
}

// conversion accepts a single contiguous initialized interval. A short
// write may leave an unwritten prefix, suffix, or both. Remove only
// independently matched unwritten edges from the two layouts, then run
// the same written mapping proof as for a complete conversion.
func (m editLayout) conversion(final editLayout) (editRun, bool) {
	if final.n < 1 || final.n > len(final.runs) || m.n < 2 || m.n > len(m.runs) || m.blocks != final.blocks || m.blocks <= 0 || m.blocks > maxOrphanBlocks || m.written() != m.n-1 {
		return editRun{}, false
	}
	if final.written() == final.n {
		return m.fills(final)
	}
	index := 0
	for !m.reserved[index] {
		index++
	}
	old := m.runs[index]
	if old.count <= 1 || old.count > m.blocks || old.logical < 0 || old.logical > maxOrphanBlocks-old.count || old.start <= 0 || old.start >= 1<<48 {
		return editRun{}, false
	}
	var head, tail int64
	var written editLayout
	for i, r := range final.runs[:final.n] {
		if !final.reserved[i] {
			written.runs[written.n] = r
			written.n++
			continue
		}
		if r.count <= 0 || r.count >= old.count || r.logical < old.logical || r.logical > old.logical+old.count-r.count {
			return editRun{}, false
		}
		offset := r.logical - old.logical
		if r.start != old.start+offset {
			return editRun{}, false
		}
		switch {
		case offset == 0 && head == 0:
			head = r.count
		case offset+r.count == old.count && tail == 0:
			tail = r.count
		default:
			return editRun{}, false
		}
	}
	if head+tail >= old.count {
		return editRun{}, false
	}
	m.runs[index] = editRun{old.logical + head, old.start + head, old.count - head - tail}
	m.blocks -= head + tail
	written.blocks = m.blocks
	return m.fills(written)
}

type reservationChange struct {
	run   editRun
	order int
}

// Walk forward from the unlinked, still unmodified inode. Each conversion
// must have its own later edit confirming the entire map BEFORE the next
// conversion or close. Another copy of the same inode does not count.
// confirmData already checked identity, counters and times at every edit.
// No result is returned if only part of the history can be established.
func (o *closedOrphan) reservationFills(live inode, block int64, m editLayout) []reservationChange {
	if o.edits < 2 || len(o.revisions) < 3 || len(o.revisions) >= maxCloseWindow || o.last.size != live.size {
		return nil
	}
	oldest := o.revisions[len(o.revisions)-1]
	if oldest.order != o.unlink || o.revisions[0].order != o.latest || o.release < 0 || o.release >= o.latest || o.unlink-o.release >= maxCloseWindow ||
		!m.fixedRevision(live, oldest.in, block) {
		return nil
	}
	var changes []reservationChange
	var pending *openRevision
	previous := oldest
	for i := len(o.revisions) - 2; i >= 0; i-- {
		v := &o.revisions[i]
		layout, ok := committedEditRoot(v.in, block)
		if !ok || v.in.size != live.size || v.order >= previous.order {
			return nil
		}
		if layout != m {
			if pending != nil || len(changes) >= 2 || !o.blockProgress(previous.in, v.in) {
				return nil
			}
			run, ok := m.conversion(layout)
			if !ok {
				return nil
			}
			changes = append(changes, reservationChange{run, v.order})
			pending = v
			m = layout
		} else if pending != nil && changeCounter(v.in.bytes) > changeCounter(pending.in.bytes) && newerModTime(pending.in.bytes, v.in.bytes) {
			pending = nil
		}
		previous = *v
	}
	if pending != nil || o.edits < 2*len(changes) || !m.fixedRevision(live, o.last, block) || !sameUnlinkedFile(previous.in, o.last) {
		return nil
	}
	return changes
}
