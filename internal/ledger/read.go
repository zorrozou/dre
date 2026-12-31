package ledger

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"os"
	"slices"
	"strings"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/safefs"
	"github.com/zorrozou/dre/internal/source"
)

func validHash(s string) bool {
	if len(s) != 64 || strings.ToLower(s) != s {
		return false
	}
	_, e := hex.DecodeString(s)
	return e == nil
}
func name(id string) string { return "catalog-" + id + ".dre" }

func (d *directory) valid(total int64) bool {
	n := d.Info
	if d.Format != magic || len(d.Sources) == 0 || len(d.Sources) > maxSourcesBytes ||
		n.Whole < 0 || n.Whole > MaxRecords || n.Labels < 0 || n.Labels > int64(MaxRecords-n.Whole) ||
		n.Contents < 0 || n.Contents > n.Whole || (n.Contents == 0) != (n.Whole == 0) ||
		n.WholeBytes < 0 || n.ContentBytes < 0 || n.ContentBytes > n.WholeBytes ||
		n.OriginalContents < 0 || n.OriginalContents > n.Contents || n.DuplicateGroups < 0 || n.DuplicateGroups > n.Contents || n.DuplicateGroups > n.Whole-n.Contents ||
		n.DistinctLabels < 0 || int64(n.DistinctLabels) > n.Labels || n.Conflicts < 0 || n.Conflicts > n.DistinctLabels ||
		int64(n.Conflicts) > n.Labels-int64(n.DistinctLabels) || n.Whole == 0 && n.Labels != 0 {
		return false
	}
	if total != int64(n.Contents)*groupWidth+int64(n.Whole)*locationWidth {
		return false
	}
	// A writer can interleave full pages of either type. All pages together
	// must partition the data area exactly, without padding or aliases.
	type piece struct{ at, size int64 }
	var parts []piece
	table := func(list []pageRef, count, width int) bool {
		if len(list) != (count+rowsPerPage-1)/rowsPerPage {
			return false
		}
		for i, r := range list {
			if !validHash(r.SHA) || r.Offset < 0 || r.Offset >= total || i > 0 && list[i-1].Offset >= r.Offset {
				return false
			}
			parts = append(parts, piece{r.Offset, int64(min(count-i*rowsPerPage, rowsPerPage) * width)})
		}
		return true
	}
	if !table(d.Groups, n.Contents, groupWidth) || !table(d.Locations, n.Whole, locationWidth) {
		return false
	}
	slices.SortFunc(parts, func(a, b piece) int {
		if a.at < b.at {
			return -1
		}
		if a.at > b.at {
			return 1
		}
		return 0
	})
	var next int64
	for _, p := range parts {
		if next != p.at {
			return false
		}
		next += p.size
	}
	return next == total
}

type readerPage struct {
	offset int64
	data   []byte
}

// Reader is scoped to one query on a single open file. A page is checked
// before any of its rows are used. Check verifies the complete file.
type Reader struct {
	f                 *os.File
	start             os.FileInfo
	dir               directory
	groups, locations readerPage
	read              int64
}

func (r *Reader) Metadata() json.RawMessage { return r.dir.Sources }
func (r *Reader) Info() Info                { return r.dir.Info }
func (r *Reader) Size() int64               { return r.start.Size() }
func (r *Reader) ReadBytes() int64          { return r.read }

func (r *Reader) fetch(b []byte, offset int64) error {
	n, err := r.f.ReadAt(b, offset)
	r.read += int64(n)
	if err != nil {
		return err
	}
	if n != len(b) {
		return c.ErrCorrupt
	}
	return nil
}

func (r *Reader) load(id string) error {
	end := r.Size() - int64(trailerSize)
	if end <= 0 || end > int64(MaxRecords)*(groupWidth+locationWidth)+maxManifest {
		return c.ErrCorrupt
	}
	var t [trailerSize]byte
	if err := r.fetch(t[:], end); err != nil {
		return err
	}
	n := int64(binary.BigEndian.Uint64(t[:8]))
	if string(t[8:]) != magic || n <= 0 || n > maxManifest || n > end {
		return c.ErrCorrupt
	}
	b := make([]byte, int(n))
	if err := r.fetch(b, end-n); err != nil {
		return err
	}
	if digest(b) != id || json.Unmarshal(b, &r.dir) != nil || !r.dir.valid(end-n) {
		return c.ErrCorrupt
	}
	canonical, err := json.Marshal(r.dir)
	if err != nil || !bytes.Equal(b, canonical) {
		return c.ErrCorrupt
	}
	return nil
}

// Read never follows a catalog symlink. The caller must discard any
// intermediate result when Read fails, including a final identity failure.
func Read(ctx context.Context, work, id string, visit func(*Reader) error) error {
	if !validHash(id) || work == "" || visit == nil {
		return c.ErrRange
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	root, err := openWork(work)
	if err != nil {
		return err
	}
	defer root.Close()
	return inspect(ctx, root, name(id), id, visit)
}

func inspect(ctx context.Context, root *os.Root, filename, id string, visit func(*Reader) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f, err := safefs.OpenRegular(root, filename)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	r := Reader{f: f, start: st}
	if err = r.load(id); err != nil {
		return err
	}
	if err = visit(&r); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	cur, err := root.Lstat(filename)
	if err != nil {
		return err
	}
	if !source.Unchanged(st, cur) {
		return c.ErrIdentity
	}
	return nil
}

func (r *Reader) row(ctx context.Context, index, count, width int, table []pageRef, cache *readerPage) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if index < 0 || index >= count {
		return nil, c.ErrRange
	}
	i := index / rowsPerPage
	slot := table[i]
	if len(cache.data) == 0 || cache.offset != slot.Offset {
		n := min(count-i*rowsPerPage, rowsPerPage) * width
		buf := cache.data
		cache.data = nil
		if cap(buf) < n {
			buf = make([]byte, rowsPerPage*width)
		}
		buf = buf[:n]
		if err := r.fetch(buf, slot.Offset); err != nil {
			return nil, err
		}
		if digest(buf) != slot.SHA {
			return nil, c.ErrCorrupt
		}
		cache.offset = slot.Offset
		cache.data = buf
	}
	pos := (index % rowsPerPage) * width
	return cache.data[pos : pos+width], nil
}

func (r *Reader) Group(ctx context.Context, i int) (Group, error) {
	n := r.dir.Info
	b, err := r.row(ctx, i, n.Contents, groupWidth, r.dir.Groups, &r.groups)
	if err != nil {
		return Group{}, err
	}
	g := getGroup(b)
	if g.Size < 0 || g.Size > n.ContentBytes || g.Start < 0 || g.Start >= n.Whole || g.Copies <= 0 || g.Copies > n.Whole-g.Start ||
		g.Jobs <= 0 || g.Jobs > MaxSources || g.Jobs > g.Copies || g.Original < 0 || g.Original > g.Copies || g.Shared < 0 || g.Shared > g.Copies ||
		g.Structured < 0 || g.Mapped < 0 || g.Verified < 0 || int64(g.Structured)+int64(g.Mapped)+int64(g.Verified) != int64(g.Copies) ||
		g.FirstSource < 0 || g.FirstSource >= MaxSources || g.FirstReceipt < 0 {
		return Group{}, c.ErrCorrupt
	}
	return g, nil
}
func (r *Reader) Location(ctx context.Context, i int) (Location, error) {
	b, err := r.row(ctx, i, r.dir.Info.Whole, locationWidth, r.dir.Locations, &r.locations)
	if err != nil {
		return Location{}, err
	}
	l := getLocation(b)
	if !l.valid() || b[9]|b[10]|b[11] != 0 {
		return Location{}, c.ErrCorrupt
	}
	return l, nil
}

// Find returns a half-open range. A digest may have more than one length.
// No distinction between an absent digest and a corrupt search path is lost.
func (r *Reader) Find(ctx context.Context, h [32]byte) (int, int, error) {
	bound := func(lo int, upper bool) (int, error) {
		hi := r.dir.Info.Contents
		for lo < hi {
			mid := lo + (hi-lo)/2
			g, err := r.Group(ctx, mid)
			if err != nil {
				return 0, err
			}
			rel := bytes.Compare(g.Digest[:], h[:])
			if rel < 0 || upper && rel == 0 {
				lo = mid + 1
			} else {
				hi = mid
			}
		}
		return lo, nil
	}
	a, err := bound(0, false)
	if err != nil {
		return 0, 0, err
	}
	if a == r.dir.Info.Contents {
		return a, a, nil
	}
	g, err := r.Group(ctx, a)
	if err != nil {
		return 0, 0, err
	}
	if g.Digest != h {
		return a, a, nil
	}
	if a+1 == r.dir.Info.Contents {
		return a, a + 1, nil
	}
	next, err := r.Group(ctx, a+1)
	if err != nil {
		return 0, 0, err
	}
	if next.Digest != h {
		return a, a + 1, nil
	}
	b, err := bound(a+2, true)
	if err != nil {
		return 0, 0, err
	}
	return a, b, nil
}

// Check reconstructs every group from its locations and enforces a single
// ordered partition. Source paths are never stored, so label counts are
// committed summary data, not newly observed names.
func (r *Reader) Check(ctx context.Context, visit func(Location, int64) error) error {
	n := r.Info()
	got := Info{Labels: n.Labels, DistinctLabels: n.DistinctLabels, Conflicts: n.Conflicts}
	var last Key
	for i := 0; i < n.Contents; i++ {
		g, err := r.Group(ctx, i)
		if err != nil {
			return err
		}
		if g.Start != got.Whole || i > 0 && !last.before(g.Key) {
			return c.ErrCorrupt
		}
		last = g.Key
		reconstructed := Group{Key: g.Key, Start: g.Start}
		var prev Location
		for j := 0; j < g.Copies; j++ {
			l, err := r.Location(ctx, g.Start+j)
			if err != nil {
				return err
			}
			if j > 0 && !prev.before(l) {
				return c.ErrCorrupt
			}
			if visit != nil {
				if err := visit(l, g.Size); err != nil {
					return err
				}
			}
			reconstructed.count(l, prev)
			prev = l
		}
		if g != reconstructed {
			return c.ErrCorrupt
		}
		if err := got.add(g); err != nil {
			return err
		}
	}
	if got != n {
		return c.ErrCorrupt
	}
	return ctx.Err()
}
