package f2fs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"math/bits"

	"github.com/zorrozou/dre/pkg/cluster"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	h "github.com/zorrozou/dre/pkg/history"
)

const (
	compact    = 4
	sumEntries = perSeg * 7
	spare      = blockSize - sumEntries - 5
)

type nodeRef struct {
	version      byte
	ino, address uint32
}

func nodeValue(b []byte) nodeRef { return nodeRef{b[0], u32(b, 1), u32(b, 5)} }

type segment struct {
	kind uint16
	live [64]byte
}
type checkpoint struct {
	*disk
	at           uint32
	version      uint64
	hash         [32]byte
	header       []byte
	natTable     *cluster.PairTable
	nodes        map[uint32]nodeRef
	active       map[uint32][]byte
	segmentsMap  []segment
	sitOverrides int
	cache        map[uint32][]byte
}

func (d *disk) loadHeader(ctx context.Context, at uint32) (*checkpoint, error) {
	p, e := d.read(ctx, at)
	if e != nil {
		return nil, e
	}
	if u32(p, 164) != 4092 || u32(p, 4092) != crc(magic, p[:4092]) {
		return nil, f.ErrCorrupt
	}
	n := u32(p, 136)
	if n < 2 || n > perSeg {
		return nil, f.ErrCorrupt
	}
	last, e := d.read(ctx, at+n-1)
	if e != nil {
		return nil, e
	}
	if !bytes.Equal(p, last) {
		return nil, f.ErrCorrupt
	}
	return &checkpoint{disk: d, at: at, header: p, version: u64(p, 0), active: map[uint32][]byte{}, cache: map[uint32][]byte{}, nodes: map[uint32]nodeRef{}}, nil
}
func (c *checkpoint) table(start, end, off, n, group uint32) (*cluster.PairTable, error) {
	if start >= end || uint64(end-start) != uint64(n)*16 || n == 0 || n > 4092 || off > 4092-n {
		return nil, f.ErrCorrupt
	}
	bitset, e := cluster.NewTable(c.member.View, f.Span{Offset: int64(c.at)*blockSize + int64(off), Length: int64(n)}, 1, cluster.MSB0)
	if e != nil {
		return nil, e
	}
	return cluster.NewPairTable(c.member.View, f.Span{Offset: int64(start) * blockSize, Length: int64(end-start) * blockSize}, blockSize, uint64(group), bitset)
}
func bitAt(a []byte, n uint32) bool { return a[n/8]&(0x80>>(n%8)) != 0 }

func (c *checkpoint) load(ctx context.Context) error {
	p := c.header
	flags := u32(p, 132)
	if flags&1 == 0 || flags&^uint32(1|4|64|128|256|512) != 0 || u32(p, 140) != 1 {
		return unsupported
	}
	total := int(u32(p, 136))
	if total < 6 || total > 8 || flags&compact == 0 && total != 8 || u64(p, 16) < 1 || u64(p, 16) > u64(p, 8) || u64(p, 8) > uint64(c.segments)*perSeg || u32(p, 148) == 0 || u32(p, 148) > u32(p, 144) {
		return f.ErrCorrupt
	}
	sizes := u32(p, 156)
	sit, e := c.table(c.sit, c.nat, 192, sizes, (c.nat-c.sit)/2)
	if e != nil {
		return e
	}
	c.natTable, e = c.table(c.nat, c.ssa, 192+sizes, u32(p, 160), perSeg)
	if e != nil {
		return e
	}
	hash := sha256.New()
	hash.Write(p)
	raw := make([][]byte, total-2)
	for i := range raw {
		b, e := c.read(ctx, c.at+1+uint32(i))
		if e != nil {
			return e
		}
		raw[i] = b
		hash.Write(b)
	}
	copy(c.hash[:], hash.Sum(nil))
	natlog, sitlog, e := c.summaries(raw, flags&compact != 0)
	if e != nil {
		return e
	}
	if int(u16(natlog, 0)) > (spare-2)/13 || int(u16(sitlog, 0)) > (spare-2)/78 {
		return f.ErrCorrupt
	}
	for i := 0; i < int(u16(natlog, 0)); i++ {
		j := 2 + 13*i
		id := u32(natlog, j)
		if id < 3 || uint64(id) >= uint64(c.ssa-c.nat)/2*455 {
			return f.ErrCorrupt
		}
		if _, ok := c.nodes[id]; ok {
			return f.ErrCorrupt
		}
		c.nodes[id] = nodeValue(natlog[j+4:])
	}
	overrides := map[uint32][]byte{}
	for i := 0; i < int(u16(sitlog, 0)); i++ {
		j := 2 + 78*i
		seg := u32(sitlog, j)
		if seg >= c.segments || overrides[seg] != nil {
			return f.ErrCorrupt
		}
		overrides[seg] = sitlog[j+4 : j+78]
	}
	c.sitOverrides = len(overrides)
	return c.checkSegments(ctx, sit, overrides)
}

// The current segments have their summaries inside this checkpoint, even
// when a previous version of the same segment has an external SSA page.
func (c *checkpoint) summaries(raw [][]byte, packed bool) ([]byte, []byte, error) {
	p := c.header
	nodes := len(raw) - 3
	pos, page := 2*spare, 0
	for i := 0; i < 6; i++ {
		off := 84 + 4*i
		if i >= 3 {
			off = 36 + 4*(i-3)
		}
		seg := u32(p, off)
		if seg >= c.segments || c.active[seg] != nil {
			return nil, nil, f.ErrCorrupt
		}
		if i >= 3 {
			b := raw[nodes+i-3]
			if b[4091] != 1 {
				return nil, nil, f.ErrCorrupt
			}
			c.active[seg] = b[:sumEntries]
			continue
		}
		if !packed {
			if raw[i][4091] != 0 {
				return nil, nil, f.ErrCorrupt
			}
			c.active[seg] = raw[i][:sumEntries]
			continue
		}
		n := int(u16(p, 116+2*i))
		if n > perSeg || p[176+i] > 1 {
			return nil, nil, f.ErrCorrupt
		}
		if p[176+i] == 1 {
			n = perSeg
		}
		b := make([]byte, sumEntries)
		for j := 0; j < n; j++ {
			if pos+7 > blockSize-5 {
				page++
				pos = 0
			}
			if page >= nodes {
				return nil, nil, f.ErrCorrupt
			}
			copy(b[j*7:j*7+7], raw[page][pos:pos+7])
			pos += 7
		}
		c.active[seg] = b
	}
	if packed {
		if page+1 != nodes {
			return nil, nil, f.ErrCorrupt
		}
		return raw[0][:spare], raw[0][spare : 2*spare], nil
	}
	return raw[0][sumEntries:4091], raw[2][sumEntries:4091], nil
}
func (c *checkpoint) checkSegments(ctx context.Context, table *cluster.PairTable, changes map[uint32][]byte) error {
	if uint64(c.segments) > uint64(c.nat-c.sit)/2*55 {
		return f.ErrCorrupt
	}
	c.segmentsMap = make([]segment, c.segments)
	var page []byte
	var total, nodes uint64
	for i := uint32(0); i < c.segments; i++ {
		if i%55 == 0 {
			slot, e := table.Select(ctx, uint64(i/55))
			if e != nil {
				return e
			}
			page, e = c.read(ctx, uint32(slot.Bytes.Offset/blockSize))
			if e != nil {
				return e
			}
		}
		b := changes[i]
		if b == nil {
			off := (i % 55) * 74
			b = page[off : off+74]
		}
		s := segment{kind: u16(b, 0) >> 10, live: [64]byte(b[2:66])}
		count := 0
		for _, x := range s.live {
			count += bits.OnesCount8(x)
		}
		if uint16(count) != u16(b, 0)&1023 || s.kind > 5 {
			return f.ErrCorrupt
		}
		total += uint64(count)
		if s.kind >= 3 {
			nodes += uint64(count)
		}
		c.segmentsMap[i] = s
	}
	if total != u64(c.header, 16) || nodes != uint64(u32(c.header, 144)) {
		return f.ErrCorrupt
	}
	return nil
}

// F2FS serial numbers wrap. Convert the verified pair to monotonically
// increasing ranks before asking the generic selector to compare roots.
func ranks(a, b *checkpoint) ([2]uint64, error) {
	pair := [2]uint64{1, 1}
	if a != nil && b != nil && a.version != b.version {
		delta := b.version - a.version
		if delta == 1<<63 {
			return pair, f.ErrCorrupt
		}
		if delta < 1<<63 {
			pair[1] = 2
		} else {
			pair[0] = 2
		}
	}
	return pair, nil
}
func (d *disk) choose(ctx context.Context) (*checkpoint, int, error) {
	var seq [2]*checkpoint
	var roots []h.Checkpoint[[32]byte]
	line := "f2fs/" + d.id
	for i := range seq {
		item, e := d.loadHeader(ctx, d.cp+uint32(i)*perSeg)
		if e != nil && !damage(e) {
			return nil, 0, e
		}
		seq[i] = item
	}
	order, e := ranks(seq[0], seq[1])
	if e != nil {
		return nil, 0, e
	}
	w := h.Window{Timeline: line, Start: 1, End: 2}
	accepted := 0
	var valid [2]bool
	for i, item := range seq {
		if item == nil {
			continue
		}
		state := h.Present
		if e = item.load(ctx); e != nil {
			if e != unsupported && !damage(e) {
				return nil, 0, e
			}
			state = h.Unavailable
			// A verified dirty or unsupported pack is a barrier even if a
			// separate clean copy claims the same commit number.
			if e == unsupported {
				state = h.Revoked
			}
		} else {
			accepted++
			valid[i] = true
		}
		roots = append(roots, h.Checkpoint[[32]byte]{At: h.Stamp{Timeline: line, Order: order[i]}, Source: fmt.Sprintf("cp-%d", item.at), Root: item.hash, State: state})
	}
	pin, e := h.Select(ctx, w, h.Stamp{Timeline: line, Order: w.End}, roots)
	if e != nil {
		return nil, 0, e
	}
	root, ok := pin.Root()
	if !ok {
		return nil, 0, f.ErrCorrupt
	}
	for i, item := range seq {
		if valid[i] && item != nil && order[i] == pin.Stamp().Order && item.hash == root && len(item.segmentsMap) == int(d.segments) {
			return item, accepted, nil
		}
	}
	return nil, 0, f.ErrCorrupt
}
