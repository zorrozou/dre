package ext4

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"sort"

	"github.com/zorrozou/dre/internal/fs/ext4/jbd2"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func (d Driver) WithLeafEvidence(allocated bool) (f.Driver, error) {
	if d.methods&aggressiveMethod == 0 {
		return nil, f.ErrRange
	}
	d.leafEvidence = true
	d.scanAllocated = allocated
	return d, nil
}

func (s *scanner) retainedExtent(in inode) bool {
	return s.methods&aggressiveMethod != 0 && in.size > 0 && in.flags&extentFlag != 0 && in.links == 0 && in.dtime != 0
}

type leafExtent struct {
	logical, physical, count int64 // filesystem blocks
	unwritten                bool
}

// A detached leaf has no trusted object number for the inode-seeded CRC.
// Enforce structure, exact fanout, physical disjointness and logical order.
// Never infer a parent, file length or zeros between consecutive extents.
func decodeLeaf(b []byte, page, blocks int64) ([]leafExtent, error) {
	return readLeaf(b, page, blocks, true)
}

// For historical candidates with an independent content check, an
// explicitly smaller recorded fanout can still fit the physical page.
// Retain exact fanout for the active-volume fragment heuristic.
func readLeaf(b []byte, page, blocks int64, full bool) ([]leafExtent, error) {
	if len(b) < 1024 || len(b) > 65536 || len(b)&(len(b)-1) != 0 || page <= 0 || page >= blocks {
		return nil, f.ErrRange
	}
	capacity, declared := (len(b)-12)/12, int(u16(b, 4))
	if u16(b, 0) != 0xf30a || u16(b, 6) != 0 || declared == 0 || declared > capacity || full && declared != capacity || u16(b, 2) == 0 {
		return nil, nil
	}
	count := int(u16(b, 2))
	if count > declared {
		return nil, f.ErrCorrupt
	}
	var out []leafExtent
	var end, total int64
	for i := 0; i < count; i++ {
		at := 12 + 12*i
		entry := leafExtent{logical: int64(u32(b, at)), count: int64(u16(b, at+4)), physical: int64(u32(b, at+8)) | int64(u16(b, at+6))<<32}
		if entry.count > 32768 {
			entry.unwritten = true
			entry.count -= 32768
		}
		if entry.count == 0 || entry.logical < end || entry.logical > 1<<32-entry.count || entry.physical <= 0 || entry.physical > blocks-entry.count || entry.physical <= page && page < entry.physical+entry.count {
			return nil, f.ErrCorrupt
		}
		total += entry.count
		if total > 1<<20 {
			return nil, f.ErrRange
		}
		end = entry.logical + entry.count
		out = append(out, entry)
	}
	sorted := append([]leafExtent(nil), out...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].physical < sorted[j].physical })
	for i := 1; i < len(sorted); i++ {
		if sorted[i].physical < sorted[i-1].physical+sorted[i-1].count {
			return nil, f.ErrCorrupt
		}
	}
	return out, nil
}

func (s *scanner) leafObject(ctx context.Context, page int64, b []byte, witness *change) (f.Object, bool, error) {
	d := s.d
	var empty f.Object
	entries, e := decodeLeaf(b, page, d.blocks)
	if e != nil || len(entries) == 0 {
		return empty, false, e
	}
	var runs []f.Run
	anyData := false
	for _, entry := range entries {
		for j := int64(0); j < entry.count; j++ {
			if j%256 == 0 {
				if e := ctx.Err(); e != nil {
					return empty, false, e
				}
			}
			no := entry.physical + j
			state := f.Data
			why := ""
			if entry.unwritten {
				why = "unwritten allocation without an authenticated owner"
			} else if witness != nil && s.history.blocked(uint64(no), witness.order) {
				why = "later revocation of referenced data block"
			} else if d.metadataBlock(no) {
				why = "reserved metadata block"
			} else {
				used, e := d.blockUsed(ctx, no)
				if e != nil {
					if !isolated(e) {
						return empty, false, e
					}
					why = "allocation unavailable"
				} else if used {
					why = "block currently allocated"
				}
			}
			if why != "" {
				state = f.Missing
			} else {
				anyData = true
			}
			pos := (entry.logical + j) * d.block
			if n := len(runs); n > 0 {
				prev := &runs[n-1]
				if prev.End() == pos && prev.State == state && prev.Reason == why && (state == f.Missing || prev.Physical+prev.Length == no*d.block) {
					prev.Length += d.block
					continue
				}
			}
			if len(runs) >= 16384 {
				return empty, false, f.ErrRange
			}
			r := f.Run{Span: f.Span{Offset: pos, Length: d.block}, State: state, Reason: why}
			if state == f.Data {
				r.Member = d.member.ID
				r.Physical = no * d.block
			}
			runs = append(runs, r)
		}
	}
	if !anyData {
		return empty, false, nil
	}
	key := f.Key{Volume: d.id, Object: fmt.Sprintf("detached-leaf-%d", page)}
	kind := "free"
	if witness != nil {
		kind = "allocated"
	}
	why := fmt.Sprintf("%s extent leaf at member block %d, %d records, no authenticated parent or EOF, last blocks can contain slack", kind, page, len(entries))
	o, e := f.FragmentObject(key, runs, why)
	if e != nil {
		return empty, false, e
	}
	o.Evidence = append(o.Evidence, f.Finding{Check: "extent checksum", Result: "unknown", Reason: "detached leaf has no confirmed inode and generation"})
	if s.leafEvidence {
		o.Evidence = append(o.Evidence, f.Finding{Check: "extent leaf fingerprint", Result: "observed", Reason: fmt.Sprintf("member block %d, %d bytes, SHA-256 %x; page identity alone does not establish ownership", page, len(b), sha256.Sum256(b))})
	}
	if witness != nil {
		e = s.restrictAllocated(ctx, witness, &o)
	} else {
		e = s.restrictLeaf(ctx, page, b, &o)
	}
	if e != nil {
		return empty, false, e
	}
	return o, true, nil
}

// If a byte-identical committed page survives, a later claim or write
// can exclude its obsolete data even when the blocks have become free again.
func (s *scanner) restrictLeaf(ctx context.Context, page int64, b []byte, o *f.Object) error {
	h, e := s.journal(ctx)
	if e != nil {
		if !isolated(e) && !errors.Is(e, jbd2.ErrUnsupported) {
			return e
		}
		s.history = &history{problem: "no usable journal for detached leaf"}
		h = s.history
	}
	refs := h.byBlock[uint64(page)]
	for i := len(refs) - 1; i >= 0; i-- {
		ch := refs[i]
		old, _, e := h.read(ctx, ch.ref, s.d.block)
		if e != nil {
			return e
		}
		if !bytes.Equal(old, b) || h.usage == nil {
			continue
		}
		runs, blocked, e := h.usage.RestrictDeleted(ctx, s.d.member, h.stamp(ch.order), "", o.Runs)
		if e != nil {
			return e
		}
		o.Runs = runs
		o.Evidence = append(o.Evidence, f.Finding{Check: "fragment history", Result: "compared", Reason: fmt.Sprintf("identical page in transaction %d, %d bytes excluded by later reuse, original ownership unknown", h.index.Transactions[ch.order].Sequence, blocked)})
		return nil
	}
	o.Evidence = append(o.Evidence, f.Finding{Check: "fragment history", Result: "unknown", Reason: "no matching committed page, currently free blocks may have been reused"})
	return nil
}

// The cursor is a physical block relative to this volume. Scan only
// free ranges plus any authorized metadata witnesses. A short read retries at single-block precision.
func (s *scanner) leaves(ctx context.Context, cursor uint64, limit int) (f.Batch, error) {
	d := s.d
	var batch f.Batch
	if cursor > uint64(d.blocks) || limit < 1 {
		return batch, f.ErrRange
	}
	at := max(d.first+1, int64(cursor))
	end := min(d.blocks, at+(16<<20)/d.block)
	problem := func(block int64, why string) {
		if len(batch.Issues) < 128 {
			batch.Issues = append(batch.Issues, f.Finding{Check: "detached extent scan", Result: "unknown", Reason: fmt.Sprintf("block %d: %s", block, why)})
		}
	}
	h, err := s.allocatedIndex(ctx)
	if err != nil {
		return batch, err
	}
	if s.scanAllocated && h == nil && cursor == 0 {
		batch.Issues = append(batch.Issues, f.Finding{Check: "allocated extent survey", Result: "unknown", Reason: "no complete journal index for corroborating allocated pages; free leaf scan retained"})
	}
	for at < end && len(batch.Objects) < limit {
		if e := ctx.Err(); e != nil {
			return batch, e
		}
		group := (at - d.first) / d.bpg
		stop := min(end, d.first+(group+1)*d.bpg, at+(1<<20)/d.block)
		if _, e := d.blockUsed(ctx, at); e != nil {
			if !isolated(e) {
				return batch, e
			}
			problem(at, "unavailable allocation group")
			at = min(end, d.first+(group+1)*d.bpg)
			continue
		}
		bits := d.cache[group*2]
		if int64(len(bits)) != d.bpg/8 {
			return batch, f.ErrCorrupt
		}
		allocated := func(b int64) bool {
			k := (b - d.first) % d.bpg
			return bits[k/8]&(1<<uint(k%8)) != 0
		}
		skip := func(b int64) bool {
			return d.metadataBlock(b) || allocated(b) && !s.mayObserve(h, b)
		}
		for at < stop && skip(at) {
			at++
		}
		if at == stop {
			continue
		}
		begin := at
		for at < stop && !skip(at) {
			at++
		}
		data, e := d.read(ctx, begin*d.block, (at-begin)*d.block)
		if e != nil && !isolated(e) {
			return batch, e
		}
		for page := begin; page < at; page++ {
			var b []byte
			if data != nil {
				start := (page - begin) * d.block
				b = data[start : start+d.block]
			} else {
				b, e = d.read(ctx, page*d.block, d.block)
				if e != nil {
					if !isolated(e) {
						return batch, e
					}
					if allocated(page) {
						problem(page, "unreadable allocated metadata")
					} else {
						problem(page, "unreadable free block")
					}
					continue
				}
			}
			if u16(b, 0) != 0xf30a {
				continue
			}
			var witness *change
			if allocated(page) {
				witness, e = s.checkAllocated(ctx, h, page, b)
				if e != nil {
					if !isolated(e) {
						return batch, e
					}
					problem(page, "allocated extent page could not be corroborated")
					continue
				}
			}
			o, ok, e := s.leafObject(ctx, page, b, witness)
			if e != nil {
				if !isolated(e) {
					return batch, e
				}
				problem(page, "invalid or excessive extent leaf")
				continue
			}
			if ok {
				batch.Objects = append(batch.Objects, o)
				if len(batch.Objects) >= limit {
					at = page + 1
					break
				}
			}
		}
	}
	batch.Done = at >= d.blocks
	batch.Next = uint64(d.inodes) + uint64(at)
	return batch, nil
}
