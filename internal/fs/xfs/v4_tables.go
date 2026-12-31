package xfs

import (
	"context"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// V4 stores one two-byte largest-free length per logical data page.
// Each XD2F starts at the next complete table boundary. Its used
// count must match the independently established mapping. Check
// the position of every unused slot before accepting any data.
func v4TableCount(size int64, n int) int {
	if size < 512 || size > 65536 || !pow2(size) || n < 1 || n > v4DirectoryPages || int64(n)*size > v4DirectoryBytes {
		return 0
	}
	return 1 + (n-1)/int((size-16)/2)
}

func (m v4DirectoryBlocks) tableShape(size int64) bool {
	want := v4TableCount(size, len(m.data))
	if want == 0 || len(m.moreFree) != want-1 || m.free <= 0 {
		return false
	}
	seen := map[int64]bool{m.free: true}
	for _, at := range m.moreFree {
		if at <= 0 || seen[at] {
			return false
		}
		seen[at] = true
	}
	return true
}

// All addresses were observed during the bounded directory mapping
// walk. Collect only the active array, but bind each complete page,
// including its padding, to the evidence returned for this directory.
func (m v4DirectoryBlocks) readTables(ctx context.Context, size int64, read func(int64) ([]byte, error)) ([]byte, []f.DirectoryMapPage, error) {
	if !m.tableShape(size) || read == nil {
		return nil, nil, f.ErrCorrupt
	}
	n := len(m.data)
	best := make([]byte, 0, 2*n)
	width := int((size - 16) / 2)
	proofs := make([]f.DirectoryMapPage, 0, 1+len(m.moreFree))
	for i := 0; i <= len(m.moreFree); i++ {
		if e := ctx.Err(); e != nil {
			return nil, nil, e
		}
		pos := m.free
		if i > 0 {
			pos = m.moreFree[i-1]
		}
		page, e := read(pos)
		if e != nil {
			return nil, nil, e
		}
		base := i * width
		count := min(width, n-base)
		used := mappedV4Pages(m.data[base : base+count])
		if int64(len(page)) != size || string(page[:4]) != "XD2F" || u32(page, 4) != uint32(base) ||
			u32(page, 8) != uint32(count) || used == 0 || u32(page, 12) != uint32(used) {
			return nil, nil, f.ErrCorrupt
		}
		proofs = append(proofs, v4PageProof(page, pos))
		best = append(best, page[16:16+2*count]...)
	}
	if e := ctx.Err(); e != nil {
		return nil, nil, e
	}
	return best, proofs, nil
}
