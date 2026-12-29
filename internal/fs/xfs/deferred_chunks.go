package xfs

// Linux little-endian EFI and EFD log items for the ordinary data section.
const (
	extentFreeIntent uint16 = 0x1236
	extentFreeDone   uint16 = 0x1237
)

// Transactions arrive newest first. Keep the id only long enough to match a
// completion with the immediately preceding commit. It is not a stable file
// identity and must never be included in a recovery report.
type chunkFree struct {
	intent, done, follow    uint64
	otherStart, otherLength int64
}

type deferredChunks struct {
	later, completionID uint64
	next                freeWitness
	visits              int
	byBlock             map[int64]chunkFree
	disabled            bool
}

// A completion can share its commit with a new, unrelated intent.
// Keep only the next standalone completion while walking backwards. A
// second mixed commit, a multi-range item or any intervening transaction
// cannot vouch for that intent.
type freeWitness struct {
	id            uint64
	start, length int64
}

func singleFree(d *disk, b []byte, kind uint16) (freeWitness, bool) {
	if len(b) != 32 || le.Uint16(b) != kind || le.Uint16(b[2:]) != 1 || le.Uint32(b[4:]) != 1 || le.Uint32(b[28:]) != 0 {
		return freeWitness{}, false
	}
	id, length := le.Uint64(b[8:]), int64(le.Uint32(b[24:]))
	start, err := d.physical(le.Uint64(b[16:]), length)
	if err != nil || id == 0 {
		return freeWitness{}, false
	}
	return freeWitness{id, start, length}, true
}

func (x *deferredChunks) sharedCompletion(d *disk, r logRecord) bool {
	if len(r.freeItems) != 2 || x.next.id == 0 || r.lsn >= x.later {
		return false
	}
	done, ok := singleFree(d, r.freeItems[0], extentFreeDone)
	if !ok || done.length != 8 || done.start%8 != 0 {
		return false
	}
	intent, ok := singleFree(d, r.freeItems[1], extentFreeIntent)
	return ok && done.id != intent.id && intent == x.next &&
		(intent.start >= done.start+8 || intent.start+intent.length <= done.start)
}

// A malformed or excessive item disables only this extra source of proof.
// Every extent that touches a chunk participates, even one that cannot itself
// be used as proof. A zero map entry keeps an ambiguity permanent.
func (x *deferredChunks) observe(d *disk, r logRecord) {
	if x.disabled {
		return
	}
	shared := x.sharedCompletion(d, r)
	for i, b := range r.freeItems {
		// The second intent is never proof for another home. Keep
		// counting every block it touches to detect other overlaps.
		if !x.record(d, r.lsn, b, len(r.freeItems) == 1, shared && i == 0) {
			x.disabled = true
			x.next = freeWitness{}
			x.completionID = 0
			x.byBlock = nil
			return
		}
	}
	x.later = r.lsn
	x.next = freeWitness{}
	x.completionID = 0
	if shared {
		x.completionID = le.Uint64(r.freeItems[0][8:])
	} else if len(r.freeItems) == 1 {
		x.next, _ = singleFree(d, r.freeItems[0], extentFreeDone)
		x.completionID = x.next.id
	}
}

func (x *deferredChunks) record(d *disk, lsn uint64, b []byte, only, shared bool) bool {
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
		single := (only || shared) && len(b) == 32 && length == 8 && start%8 == 0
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
				pair.done = lsn
				if shared {
					pair.follow = x.later
					pair.otherStart, pair.otherLength = x.next.start, x.next.length
				}
			case single && kind == extentFreeIntent && seen && x.completionID == id && prior.intent == 0 && prior.done == x.later && lsn < prior.done:
				pair = prior
				pair.intent = lsn
			}
			x.byBlock[block] = pair
		}
	}
	return true
}

// The intent must be in the same commit as both inode-buffer cancellations.
// Changing this timestamp never proves a release on its own. The free-space
// transition still has to cover the entire chunk at exactly this completion.
func (a *dataRelease) homeTiming(d *disk, r releaseRange) chunkFree {
	direct := chunkFree{done: r.cancelled}
	if a.deferred.disabled || len(a.deferred.byBlock) == 0 || d.block != 4096 || d.inodeSize != 512 || d.inopb != 8 || d.agblocks < 8 || d.agblocks%8 != 0 || d.rtBlocks != 0 || d.releases == nil || !d.releases.complete || d.releases.invalid || !d.cleanEndpoint || d.activeTail != 0 {
		return direct
	}
	off, err := d.inodeOffset(r.number)
	if err != nil {
		return direct
	}
	block := off / d.block &^ 7
	p := a.deferred.byBlock[block]
	if p.intent != r.cancelled || p.done <= r.cancelled || p.done >= d.logHead || p.follow != 0 && (p.follow <= p.done || p.follow >= d.logHead) || !a.images[spaceImage{block / d.agblocks, r.cancelled}] {
		return direct
	}
	return p
}
