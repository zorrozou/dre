package ext4

import "bytes"

// The inline values themselves are journalled with their inode. For an
// unlinked but open file, follow only consecutive observed edits that are
// still corroborated at final close. Block-backed data needs separate proof.
type openRevision struct {
	in    inode
	order int
}

// The scanner walks backwards. Keep at most one recorded inode per
// transaction in the bounded close window, newest first.
func (o *closedOrphan) observe(now, older inode, order int) bool {
	if older.dtime != o.last.dtime || order <= o.release || order-o.release >= maxCloseWindow {
		return false
	}
	if older.flags == extentFlag && o.last.flags == extentFlag {
		return o.observeData(now, older, order)
	}
	if older.flags&inlineFlag == 0 || o.last.flags&inlineFlag == 0 {
		return (now.size == 0 || now.size == older.size) && sameUnlinkedFile(o.last, older)
	}
	if len(o.revisions) == 0 {
		if order != o.latest || now.size != 0 && now.size != older.size || !sameUnlinkedFile(o.last, older) {
			return false
		}
	} else {
		newer := o.revisions[len(o.revisions)-1]
		if order <= newer.order {
			return false
		}
		if !sameUnlinkedFile(newer.in, older) {
			if !inlineProgress(older, newer.in) {
				return false
			}
			o.edits++
		}
	}
	o.revisions = append(o.revisions, openRevision{older, order})
	return true
}

func (o *closedOrphan) atOrder(order int) inode {
	if o.edits != 0 {
		for _, r := range o.revisions {
			if r.order >= order {
				return r.in
			}
		}
	}
	return o.last
}

// Only admit an unambiguous, in-inode system.data attribute. Don't admit
// an external attribute block, a second entry, transformed data or padding
// as a source of file bytes. The same ordinary inline mapper is used later.
func journalInline(in inode) bool {
	b := in.bytes
	if len(b) < 160 || in.kind != modeFile || in.flags != inlineFlag || in.size <= 0 || in.size > int64(len(b)) ||
		u32(b, 28) != 0 || u16(b, 116) != 0 || u32(b, 104) != 0 || u16(b, 118) != 0 {
		return false
	}
	extra := int(u16(b, 128))
	entry := 128 + extra + 4
	if extra < 32 || extra%4 != 0 || entry+24 > len(b) || u32(b, entry-4) != 0xea020000 ||
		u32(b, entry+20) != 0 || b[entry] != 4 || b[entry+1] != 7 || string(b[entry+16:entry+20]) != "data" {
		return false
	}
	pos, n, err := inline(in)
	if err != nil || n != max(0, in.size-60) {
		return false
	}
	return n == 0 || pos >= int64(entry+24) && pos%4 == 0 && pos+n <= int64(len(b))
}

func changeCounter(b []byte) uint64 {
	return uint64(u32(b, 36)) | uint64(u32(b, 152))<<32
}

func newerModTime(old, new []byte) bool {
	a, b := u32(old, 136), u32(new, 136)
	if a>>2 >= 1_000_000_000 || b>>2 >= 1_000_000_000 {
		return false
	}
	left := int64(int32(u32(old, 16))) + int64(a&3)<<32
	right := int64(int32(u32(new, 16))) + int64(b&3)<<32
	return right > left || right == left && b>>2 > a>>2
}

func sameEditIdentity(a, b inode) bool {
	return a.num == b.num && a.gen == b.gen && a.flags == b.flags && len(a.bytes) == len(b.bytes) &&
		u16(a.bytes, 128) == u16(b.bytes, 128) && bytes.Equal(a.bytes[:4], b.bytes[:4]) &&
		u16(a.bytes, 24) == u16(b.bytes, 24) && u32(a.bytes, 120) == u32(b.bytes, 120) &&
		bytes.Equal(a.bytes[144:152], b.bytes[144:152]) && u32(a.bytes, 156) == u32(b.bytes, 156)
}

func inlineProgress(a, b inode) bool {
	if !journalInline(a) || !journalInline(b) || !sameEditIdentity(a, b) || a.links != 0 || b.links != 0 || a.dtime != b.dtime {
		return false
	}
	prev, next := changeCounter(a.bytes), changeCounter(b.bytes)
	return next > prev && next-prev == 1 && newerModTime(a.bytes, b.bytes)
}

// Check that the last linked version still matches the first unlinked
// record, and the last open version independently matches the terminal one.
// Never treat a changing value as permission to use a different file.
func (o *closedOrphan) confirmEdits(live, now inode) bool {
	if o.edits == 0 {
		return true
	}
	if o.last.flags == extentFlag {
		return o.confirmData(live, now)
	}
	if len(o.revisions) < 2 || !journalInline(live) || !journalInline(now) || live.links == 0 || now.links != 0 {
		return false
	}
	first := o.revisions[len(o.revisions)-1].in
	if !sameUnlinkedFile(first, live) || !sameUnlinkedFile(o.last, now) ||
		changeCounter(o.last.bytes) != changeCounter(now.bytes) || !sameEditIdentity(live, now) {
		return false
	}
	prior := live
	for i := len(o.revisions) - 1; i >= 0; i-- {
		v := o.revisions[i].in
		if !journalInline(v) || !sameEditIdentity(live, v) {
			return false
		}
		if sameUnlinkedFile(prior, v) {
			if changeCounter(prior.bytes) != changeCounter(v.bytes) {
				return false
			}
		} else if !inlineProgress(prior, v) {
			return false
		}
		prior = v
	}
	return true
}
