package xfs

// Linux little-endian EFI and EFD log items for the ordinary data section.
const (
	extentFreeIntent uint16 = 0x1236
	extentFreeDone   uint16 = 0x1237
)

// Transactions arrive newest first. Keep the id only long enough to match a
// completion with the immediately preceding commit. It is not a stable file
// identity and must never be included in a recovery report.
type chunkFree struct{ intent, done uint64 }

type deferredChunks struct {
	later, completionID uint64
	visits              int
	byBlock             map[int64]chunkFree
	disabled            bool
}

// A malformed or excessive item disables only this extra source of proof.
// Every extent that touches a chunk participates, even one that cannot itself
// be used as proof. A zero map entry keeps an ambiguity permanent.
func (x *deferredChunks) observe(d *disk, r logRecord) {
	if x.disabled {
		return
	}
	for _, b := range r.freeItems {
		if !x.record(d, r.lsn, b, len(r.freeItems) == 1) {
			x.disabled = true
			x.completionID = 0
			x.byBlock = nil
			return
		}
	}
	x.later = r.lsn
	x.completionID = 0
	if len(r.freeItems) == 1 && le.Uint16(r.freeItems[0]) == extentFreeDone {
		x.completionID = le.Uint64(r.freeItems[0][8:])
	}
}

func (x *deferredChunks) record(d *disk, lsn uint64, b []byte, only bool) bool {
	// Accept only a single region and the 64-bit, 16-byte extent layout.
	if len(b) < 32 || le.Uint16(b[2:]) != 1 || (len(b)-16)%16 != 0 || uint64(le.Uint32(b[4:])) != uint64((len(b)-16)/16) {
		return false
	}
	kind, id := le.Uint16(b), le.Uint64(b[8:])
	if id == 0 || kind != extentFreeIntent && kind != extentFreeDone {
		return false
	}
	for at := 16; at < len(b); at += 16 {
		length := int64(le.Uint32(b[at+8:]))
		start, err := d.physical(le.Uint64(b[at:]), length)
		if err != nil || le.Uint32(b[at+12:]) != 0 {
			return false
		}
		single := only && len(b) == 32 && length == 8 && start%8 == 0
		for block := start &^ 7; block < start+length; block += 8 {
			if x.visits >= 1<<16 {
				return false
			}
			x.visits++
			if x.byBlock == nil {
				x.byBlock = make(map[int64]chunkFree)
			}
			prior, seen := x.byBlock[block]
			var pair chunkFree
			switch {
			case single && kind == extentFreeDone && !seen:
				pair = chunkFree{done: lsn}
			case single && kind == extentFreeIntent && seen && x.completionID == id && prior.intent == 0 && prior.done == x.later && lsn < prior.done:
				pair = chunkFree{intent: lsn, done: prior.done}
			}
			x.byBlock[block] = pair
		}
	}
	return true
}

// The intent must be in the same commit as both inode-buffer cancellations.
// Changing this timestamp never proves a release on its own. The free-space
// transition still has to cover the entire chunk at exactly this completion.
func (a *dataRelease) homeRelease(d *disk, r releaseRange) uint64 {
	if a.deferred.disabled || len(a.deferred.byBlock) == 0 || d.block != 4096 || d.inodeSize != 512 || d.inopb != 8 || d.agblocks < 8 || d.agblocks%8 != 0 || d.rtBlocks != 0 || d.releases == nil || !d.releases.complete || d.releases.invalid || !d.cleanEndpoint || d.activeTail != 0 {
		return r.cancelled
	}
	off, err := d.inodeOffset(r.number)
	if err != nil {
		return r.cancelled
	}
	block := off / d.block &^ 7
	p := a.deferred.byBlock[block]
	if p.intent != r.cancelled || p.done <= r.cancelled || p.done >= d.logHead || !a.images[spaceImage{block / d.agblocks, r.cancelled}] {
		return r.cancelled
	}
	return p.done
}
