package engine

import (
	c "github.com/zorrozou/dre/internal/contracts"
	"strconv"
)

// A file proof has no child directory page. It references two copies of
// one inode slot in the journal and its present-day table slot. Record
// blocks may be shared by neighbours, but not the individual records.
type fileHistoryChecks struct {
	seen  map[string]bool
	slots map[int64]bool
	size  int64
}

func (x *fileHistoryChecks) valid(r *c.DirectoryReport, w c.Span, e c.DirectoryEntry, pages map[int64]bool, nameBytes int) bool {
	p := r.Pages[e.Page]
	j, f := p.Journal, e.FileRelease
	if j == nil || j.Index != nil || j.VerifiedBetween != 0 || j.LogBlock == 0 || f == nil || e.Release != nil ||
		e.Kind != "file" || e.Evidence != "journal" || e.Target != "deleted" || e.Object == p.Owner || x.seen[e.Object] ||
		e.Offset%4 != 0 || e.Offset-p.Offset < 24 || nameBytes < 1 ||
		!p.Contains(c.Span{Offset: e.Offset, Length: int64(8 + nameBytes + 12)}) {
		return false
	}
	gen, err := strconv.ParseUint(f.Generation, 10, 32)
	if err != nil || gen == 0 || strconv.FormatUint(gen, 10) != f.Generation {
		return false
	}
	n := f.RecordSize
	if n < 128 || n > r.BlockSize || n&(n-1) != 0 || r.BlockSize%n != 0 || x.size != 0 && n != x.size {
		return false
	}
	if x.seen == nil {
		x.seen = make(map[string]bool)
		x.slots = make(map[int64]bool)
		x.size = n
	}
	x.seen[e.Object] = true
	for _, off := range []int64{f.BeforeRecord, f.AfterRecord, f.CurrentRecord} {
		start := off - off%r.BlockSize
		if off <= 0 || off%n != 0 || off%r.BlockSize != f.BeforeRecord%r.BlockSize || pages[start] || x.slots[off] ||
			!w.Contains(c.Span{Offset: start, Length: r.BlockSize}) {
			return false
		}
		x.slots[off] = true
	}
	return true
}
