package lvm2

import (
	"cmp"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"hash/crc32"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	b "github.com/zorrozou/dre/pkg/btree"
)

const (
	thinPage         = 4096
	thinPageLimit    = 65536
	thinRunLimit     = 1 << 20
	thinBitmapBlocks = (thinPage - 16) * 4
	thinSuperTag     = 160774
	thinTreeTag      = 121107
	thinBitmapTag    = 240779
)

var thinCRC = crc32.MakeTable(crc32.Castagnoli)

type thinIndex struct {
	meta                      content.View
	proof                     *c.LVMThin
	digest                    hash.Hash
	seen                      map[uint64]bool
	mappings, details, bitmap uint64
}

type thinValue struct {
	raw []byte
	at  int64
}
type thinNode = b.Page[uint64, uint64, thinValue]
type thinTree = b.Tree[uint64, uint64, thinValue]
type thinLeaf = b.Leaf[uint64, uint64, thinValue]

func (i *thinIndex) page(ctx context.Context, n uint64, tag uint32) ([]byte, error) {
	if n >= i.proof.MetaBlocks || i.seen[n] {
		return nil, fmt.Errorf("%w: invalid or repeated thin metadata page %d", c.ErrCorrupt, n)
	}
	if len(i.seen) >= thinPageLimit {
		return nil, c.ErrBudget
	}
	i.seen[n] = true
	i.proof.Pages++
	p, ok, e := content.Exact(ctx, i.meta, int64(n)*thinPage, thinPage)
	if e != nil {
		return nil, e
	}
	var frame [13]byte
	le.PutUint64(frame[:], n)
	le.PutUint32(frame[8:], tag)
	if ok {
		frame[12] = 1
	}
	i.digest.Write(frame[:])
	if !ok {
		return nil, fmt.Errorf("%w: missing thin page %d", b.ErrUnavailable, n)
	}
	i.digest.Write(p)
	if ^crc32.Checksum(p[4:], thinCRC)^tag != u32(p, 0) || u64(p, 8) != n {
		return nil, fmt.Errorf("%w: checksum or address of thin page %d", b.ErrUnavailable, n)
	}
	return p, nil
}

func (i *thinIndex) super(ctx context.Context, dataBytes int64) error {
	info := i.proof
	info.MetaBlocks = uint64(i.meta.Descriptor().Read.Length / thinPage)
	a, e := i.page(ctx, 0, thinSuperTag)
	if e != nil {
		return e
	}
	if u32(a, 4) != 0 || u64(a, 32) != 27022010 || u32(a, 40) != 2 || u32(a, 340) != 8 || u32(a, 352)|u32(a, 356)|u32(a, 360) != 0 {
		return fmt.Errorf("%w: unsupported or flagged thin pool", c.ErrGrant)
	}
	if u64(a, 48) != info.Transaction || int64(u32(a, 336))*sector != info.Chunk {
		return fmt.Errorf("%w: thin pool transaction or chunk size", c.ErrIdentity)
	}
	info.PoolTime = u32(a, 44)
	if info.PoolTime > 0xffffff {
		return fmt.Errorf("%w: thin mapping clock overflow", c.ErrGrant)
	}
	// Space map roots begin with the total and used block counts. Their
	// addresses belong to the metadata LV, never to the exposed thin device.
	data, meta := u64(a, 64), u64(a, 192)
	if info.Chunk < 64<<10 || info.Chunk > 1<<30 || info.Chunk%(64<<10) != 0 ||
		data == 0 || data > 1<<40 || data != uint64(dataBytes/info.Chunk) || u64(a, 72) > data ||
		meta == 0 || meta > u64(a, 344) || u64(a, 344) > info.MetaBlocks || u64(a, 200) > meta {
		return fmt.Errorf("%w: thin pool geometry", c.ErrIdentity)
	}
	info.DataBlocks, info.MetaBlocks = data, meta
	i.mappings, i.details, i.bitmap = u64(a, 320), u64(a, 328), u64(a, 80)
	roots := map[uint64]bool{}
	for _, root := range []uint64{i.mappings, i.details, i.bitmap, u64(a, 88), u64(a, 208), u64(a, 216)} {
		if root == 0 || root >= meta || roots[root] {
			return fmt.Errorf("%w: thin root directory", c.ErrCorrupt)
		}
		roots[root] = true
	}
	// A reserved metadata snapshot is not a historical data device.
	if held := u64(a, 56); held != 0 && (held >= meta || roots[held]) {
		return c.ErrCorrupt
	}
	return nil
}

func parseThinNode(a []byte, n, pages uint64, width int) (thinNode, error) {
	var node thinNode
	if len(a) != thinPage || n == 0 || n >= pages || width != 8 && width != 16 && width != 24 {
		return node, c.ErrCorrupt
	}
	kind, count, maxEntries, size := u32(a, 4), u32(a, 16), u32(a, 20), u32(a, 24)
	if kind == 1 {
		width = 8
	}
	if kind != 1 && kind != 2 || kind == 1 && count == 0 || size != uint32(width) || maxEntries < 3 || maxEntries%3 != 0 || maxEntries > uint32((thinPage-32)/(width+8)) || count > maxEntries {
		return node, fmt.Errorf("%w: invalid thin node header", c.ErrCorrupt)
	}
	start := 32 + int(maxEntries)*8
	for j := 0; j < int(count); j++ {
		node.Keys = append(node.Keys, u64(a, 32+j*8))
		off := start + j*width
		if kind == 1 {
			child := u64(a, off)
			if child == 0 || child >= pages {
				return thinNode{}, c.ErrCorrupt
			}
			node.Children = append(node.Children, child)
		} else {
			node.Values = append(node.Values, thinValue{a[off : off+width], int64(n)*thinPage + int64(off)})
		}
	}
	return node, nil
}
func (i *thinIndex) tree(root uint64, width int) thinTree {
	return thinTree{Root: root, Compare: cmp.Compare[uint64], ID: func(n uint64) uint64 { return n },
		Limits: b.Limits{Depth: 16, Pages: thinPageLimit, Keys: thinPageLimit * 252},
		Read: func(ctx context.Context, n uint64) (thinNode, error) {
			a, e := i.page(ctx, n, thinTreeTag)
			if e != nil {
				return thinNode{}, e
			}
			return parseThinNode(a, n, i.proof.MetaBlocks, width)
		},
	}
}

func (i *thinIndex) device(ctx context.Context, blocks uint64) error {
	info := i.proof
	domain := b.Range[uint64]{End: 1 << 24}
	lookup := func(root uint64, width int) (thinValue, error) {
		v, ok, e := i.tree(root, width).Lookup(ctx, domain, uint64(info.Device))
		if e != nil {
			return thinValue{}, e
		}
		if !ok {
			return thinValue{}, fmt.Errorf("%w: thin device %d not present", c.ErrIdentity, info.Device)
		}
		return v, nil
	}
	d, e := lookup(i.details, 24)
	if e != nil {
		return e
	}
	info.Declared = u64(d.raw, 0)
	if info.Created != u64(d.raw, 8) || info.Created > info.Transaction || info.Declared > blocks {
		return fmt.Errorf("%w: thin device size or creation transaction", c.ErrIdentity)
	}
	info.CreatedAt, info.SnapshotAt = u32(d.raw, 16), u32(d.raw, 20)
	if info.CreatedAt > info.PoolTime || info.SnapshotAt > info.PoolTime {
		return c.ErrCorrupt
	}
	root, e := lookup(i.mappings, 8)
	if e != nil {
		return e
	}
	info.Root = u64(root.raw, 0)
	if info.Root == 0 || info.Root >= info.MetaBlocks || info.Root == i.bitmap {
		return c.ErrCorrupt
	}
	return nil
}

// Runs never cross a leaf or a break in physical continuity. This keeps
// every value's record address reproducible without indexing each byte.
type thinRun struct {
	lo, hi uint64
	data   int64
	record int64
}

const thinUnknown int64 = -1

func (i *thinIndex) runs(ctx context.Context, blocks uint64) ([]thinRun, error) {
	var runs []thinRun
	t := i.tree(i.proof.Root, 8)
	t.AllowGaps = true
	info := i.proof
	err := t.Walk(ctx, b.Range[uint64]{End: blocks}, func(l thinLeaf) error {
		if l.Gap != nil {
			if len(runs) >= thinRunLimit {
				return c.ErrBudget
			}
			runs = append(runs, thinRun{l.Start, l.End, thinUnknown, int64(l.Ref) * thinPage})
			info.Unknown += l.End - l.Start
			return nil
		}
		for j, k := range l.Keys {
			v := l.Values[j]
			packed := u64(v.raw, 0)
			physical := packed >> 24
			if physical >= info.DataBlocks || uint32(packed&0xffffff) > info.PoolTime {
				return fmt.Errorf("%w: invalid thin mapping", c.ErrCorrupt)
			}
			info.Observed++
			if j > 0 {
				last := &runs[len(runs)-1]
				if last.hi == k && last.data+int64(k-last.lo) == int64(physical) {
					last.hi++
					continue
				}
			}
			if len(runs) >= thinRunLimit {
				return c.ErrBudget
			}
			runs = append(runs, thinRun{k, k + 1, int64(physical), v.at})
		}
		return nil
	})
	if errors.Is(err, b.ErrLimit) {
		return nil, c.ErrBudget
	}
	if err != nil {
		return nil, err
	}
	if info.Observed > info.Declared || info.Declared-info.Observed > info.Unknown {
		return nil, fmt.Errorf("%w: incorrect thin mapping count", c.ErrIdentity)
	}
	return runs, nil
}

func (i *thinIndex) finish() {
	i.proof.Digest = hex.EncodeToString(i.digest.Sum(nil))
}
