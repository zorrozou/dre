package xfs

import (
	"bytes"
	"fmt"
	"strings"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

// Each reservation contains a verified prefix of the final data fork.
// Keep the original newest-first order of the journal. This path applies
// only to a released data inode, not a live truncation or realtime volume.
type reservationChain []inode

func releaseFork(h []inode, block int64) ([]inode, uint64, reservationChain) {
	core, empty, at := stagedFork(h)
	if at != 0 {
		return core, empty, h[len(core) : len(core)+1]
	}
	if len(core) < 4 || len(core) > 11 || block < 512 || block > 65536 || block&(block-1) != 0 {
		return core, empty, nil
	}
	i := len(core)
	for i > 0 && len(core[i-1].body) >= 16 && core[i-1].body[0]&128 != 0 {
		i--
	}
	if i < 2 || len(core)-i < 2 {
		return core, empty, nil
	}
	// Require the last reservation to match the entire written fork. A
	// shorter reservation followed directly by written data proves too little.
	final, _, last := stagedFork(core[:i+1])
	if last == 0 || len(final) != i {
		return core, empty, nil
	}
	written := core[i-1]
	if written.coreOnly || written.attr != nil || written.attributeCount != 0 || written.forkBlocks != uint64((written.size-1)/block+1) {
		return core, empty, nil
	}
	full := core[i]
	var previous uint64
	var blocks int64
	for j := len(core) - 1; j >= i; j-- {
		in := core[j]
		if in.number != written.number || in.gen != written.gen || in.birth != written.birth ||
			in.mode != regular || in.links != 1 || in.format != extents || in.realtime || !in.releaseMapped ||
			in.coreOnly || in.attr != nil || in.attributeCount != 0 || in.lsn == 0 || in.lsn >= core[j-1].lsn ||
			in.count == 0 || in.count < previous || in.count > written.count || uint64(len(in.body)) != 16*in.count ||
			!bytes.Equal(in.body, full.body[:len(in.body)]) {
			return core, empty, nil
		}
		for k := previous; k < in.count; k++ {
			b := in.body[16*k:]
			n := int64(u64(b, 8) & 0x1fffff)
			if n == 0 || int64((u64(b, 0)>>9)&((1<<54)-1)) != blocks {
				return core, empty, nil
			}
			blocks += n
		}
		// Repeated images at distinct LSNs must have identical bytes and size.
		// All intermediate ends are whole blocks. Only the completed
		// reservation may end inside its final block.
		if in.forkBlocks != uint64(blocks) || in.count < written.count && in.size != blocks*block || in.count == written.count && in.size != written.size {
			return core, empty, nil
		}
		previous = in.count
	}
	return final, empty, core[i:]
}

func (c reservationChain) first() uint64 {
	if len(c) == 0 {
		return 0
	}
	return c[len(c)-1].lsn
}

// Each extent must have one allocation at first appearance and one
// matching reservation observation for every later prefix containing it.
func (c reservationChain) claims(in inode, index int, w f.Span) (uint64, reservationKeys) {
	at := in.lsn
	var keys reservationKeys
	for _, step := range c {
		if step.count <= uint64(index) {
			break
		}
		at = step.lsn
		keys = append(keys, preallocation(in, at, w))
	}
	return at, keys
}

func (c reservationChain) evidence() f.Finding {
	var b strings.Builder
	for i := len(c) - 1; i >= 0; i-- {
		if b.Len() > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "%016x at %d extent", c[i].lsn, c[i].count)
		if c[i].count != 1 {
			b.WriteByte('s')
		}
	}
	return f.Finding{Check: "XFS reservation history", Result: "corroborated", Reason: "unwritten prefixes in order " + b.String() + ". All allocations and final in-place conversion verified"}
}

type reservationKeys []string

func singleReservation(token string) reservationKeys {
	if token == "" {
		return nil
	}
	return reservationKeys{token}
}
func (keys reservationKeys) match(v u.Observation, w f.Span) uint32 {
	for i, key := range keys {
		if ownReservation(v, key, w) {
			return 1 << uint(i)
		}
	}
	return 0
}
