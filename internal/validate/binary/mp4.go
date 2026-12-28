package binary

// ISO Base Media File Format and the QuickTime File Format. Box sizes
// are relative to their headers, while classic chunk positions are
// relative to the beginning of this candidate, not the enclosing disk.
import (
	"context"
	"sort"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
)

type mpBox struct {
	kind             string
	start, data, end int64
	open             bool
}

func (x mpBox) size() int64 { return x.end - x.data }

type mpData struct {
	start, end, used int64
}

type mpChunk struct{ start, end int64 }

type mpTrack struct {
	entries  uint32
	defaults *mpDefault
}
type mpDefault struct{ desc, size uint32 }

type mpReader struct {
	scope
	err                        error
	why                        string
	limited                    bool
	boxes                      int
	tableBytes                 int64
	containerEnd               int64
	samples                    uint64
	media                      []mpData
	spans                      []mpChunk
	fragmentStart, fragmentEnd int64
	tracks                     map[uint32]mpTrack
	moofs                      []mpBox
	fragments                  map[int64]bool
	hasMovieExt                bool
}

func (r *mpReader) stop(why string) bool {
	if r.why == "" {
		r.why = why
		r.limited = true
	}
	return false
}
func (r *mpReader) get(pos, n int64) []byte {
	if r.err != nil || r.why != "" {
		return nil
	}
	b, ok, e := r.read(pos, n)
	if e != nil {
		r.err = e
		return nil
	}
	if !ok {
		r.stop("missing MP4 metadata")
		return nil
	}
	return b
}

func mpPrintable(s []byte) bool {
	for _, b := range s {
		if b < 0x20 || b > 0x7e {
			return false
		}
	}
	return true
}

// Base header h may already have been read while checking the next
// top-level box. Never extend a child beyond its parent's stated span.
func (r *mpReader) box(pos, end int64, h []byte, top bool) (mpBox, bool) {
	var x mpBox
	if end-pos < 8 {
		return x, false
	}
	r.boxes++
	if r.boxes > 1<<20 {
		return x, r.stop("MP4 box count limit")
	}
	if h == nil {
		h = r.get(pos, 8)
	}
	if h == nil {
		return x, false
	}
	x.kind = string(h[4:8])
	x.start = pos
	x.data = pos + 8
	size := uint64(be.Uint32(h))
	if size == 1 {
		if end-pos < 16 {
			return x, false
		}
		b := r.get(pos+8, 8)
		if b == nil {
			return x, false
		}
		size = be.Uint64(b)
		x.data += 8
	} else if size == 0 {
		if !top || x.kind != "mdat" {
			return x, false
		}
		x.open = true
		size = uint64(end - pos)
	}
	if x.kind == "uuid" {
		x.data += 16
	}
	if size < uint64(x.data-pos) || size > uint64(end-pos) {
		return x, false
	}
	x.end = pos + int64(size)
	return x, true
}

func (r *mpReader) children(parent mpBox, fn func(mpBox) bool) bool {
	for pos := parent.data; pos < parent.end; {
		item, ok := r.box(pos, parent.end, nil, false)
		if !ok || !fn(item) {
			return false
		}
		pos = item.end
	}
	return true
}

func (r *mpReader) head(b mpBox, n int64) []byte {
	if n <= 0 || n > b.size() {
		return nil
	}
	return r.get(b.data, n)
}

// Read bounded tables, never the whole mdat payload.
func (r *mpReader) table(b mpBox, minSize int64) []byte {
	n := b.size()
	if n < minSize {
		return nil
	}
	if n > (64<<20)-r.tableBytes {
		r.stop("MP4 table budget")
		return nil
	}
	r.tableBytes += n
	return r.get(b.data, n)
}

func (r *mpReader) addSamples(n uint32) bool {
	r.samples += uint64(n)
	if r.samples > 1<<31 {
		return r.stop("MP4 sample count limit")
	}
	return true
}

// Only the body of a single mdat can contain a local chunk or run.
// Absolute file offsets and sums remain unsigned until checked.
func (r *mpReader) reference(start, n uint64) bool {
	if start > uint64(r.limit) || n > uint64(r.limit)-start {
		return false
	}
	i := sort.Search(len(r.media), func(i int) bool { return r.media[i].end > int64(start) })
	if i == len(r.media) {
		return false
	}
	m := &r.media[i]
	if int64(start) < m.start || int64(start+n) > m.end {
		return false
	}
	if r.fragmentEnd > 0 && (int64(start) < r.fragmentStart || int64(start+n) > r.fragmentEnd) {
		return false
	}
	if n > 0 {
		if len(r.spans) >= 1<<20 {
			return r.stop("MP4 chunk count limit")
		}
		m.used = max(m.used, int64(start+n))
		r.spans = append(r.spans, mpChunk{int64(start), int64(start + n)})
	}
	return true
}

// Chunks may be interleaved in file order across tracks. An exact
// shared span is allowed; a partial overlap needs separate evidence.
func (r *mpReader) disjoint() bool {
	sort.Slice(r.spans, func(i, j int) bool { return r.spans[i].start < r.spans[j].start })
	for i, current := range r.spans {
		if i > 0 && current.start < r.spans[i-1].end && current != r.spans[i-1] {
			return false
		}
	}
	return true
}

func mpTop(kind string) bool {
	switch kind {
	case "moov", "mdat", "moof", "mfra", "free", "wide", "skip", "uuid", "meta", "udta", "sidx", "styp", "pdin", "emsg", "prft", "ssix", "pssh":
		return true
	}
	return false
}

func (r *mpReader) check() (int64, bool, bool) {
	f, ok := r.box(0, r.limit, nil, true)
	if !ok || f.kind != "ftyp" || f.size() < 8 || f.size() > 4096 || f.size()%4 != 0 {
		return 0, false, false
	}
	brand := r.head(f, f.size())
	if brand == nil || !mpPrintable(brand[:4]) || !mpPrintable(brand[8:]) {
		return 0, false, false
	}
	var movie, random mpBox
	end := f.end
	open := false
	for count := 0; end < r.limit; count++ {
		if count >= 1<<16 {
			return 0, false, r.stop("MP4 top-level count limit")
		}
		if r.limit-end < 8 {
			break
		}
		// A separate file may start immediately after the last complete box.
		// A gap in trailing space is not part of the preceding media.
		h, ok, e := r.read(end, 8)
		if e != nil {
			r.err = e
			return 0, false, false
		}
		if !ok || !mpTop(string(h[4:])) {
			break
		}
		x, ok := r.box(end, r.limit, h, true)
		if !ok {
			return 0, false, r.stop("incomplete or inconsistent MP4 box length")
		}
		switch x.kind {
		case "moov":
			if movie.kind != "" {
				return 0, false, false
			}
			movie = x
		case "mdat":
			if x.size() > 0 {
				r.media = append(r.media, mpData{start: x.data, end: x.end})
			}
			open = x.open
		case "moof":
			r.moofs = append(r.moofs, x)
		case "mfra":
			if random.kind != "" {
				return 0, false, false
			}
			random = x
		}
		end = x.end
	}
	if len(r.media) == 0 || movie.kind == "" || !r.movie(movie) {
		return 0, false, false
	}
	if !r.checkFragments(random) || !r.disjoint() {
		return 0, false, false
	}
	for _, m := range r.media {
		if m.used == 0 {
			return 0, false, false
		}
	}
	if open {
		// Zero denotes file EOF. That boundary is unknown on a disk, even
		// if every packet location is known. Only offer the proven prefix.
		return r.media[len(r.media)-1].used, true, true
	}
	if r.limit-end < 8 && r.limit < r.containerEnd {
		return end, true, true
	}
	return end, false, true
}

// Remember the proven media bounds of earlier files in this view.
// Without them the movie index after an mdat looks like an extra moov
// on the final nested file. Replay those declarations after a restart.
func PrepareMP4(ctx context.Context, v content.View, starts, _ []int64, q c.Request) (validate.Prepared, error) {
	limits := &memberLimits{starts: starts}
	return prepareRecords(ctx, v, starts, q, func(ctx context.Context, v content.View, off int64, q c.Request, _ recordSet) ([]validate.Match, error) {
		return mpCandidate(ctx, v, off, q, limits)
	})
}

func MP4(ctx context.Context, v content.View, off int64, _ []int64, q c.Request) ([]validate.Match, error) {
	return mpCandidate(ctx, v, off, q, nil)
}

func mpCandidate(ctx context.Context, v content.View, off int64, q c.Request, limits *memberLimits) ([]validate.Match, error) {
	s, err := window(ctx, v, off, q, "mp4")
	if err != nil {
		return nil, err
	}
	endLimit := limits.end(off, v.Descriptor().Read.End()) - off
	s.limit = min(s.limit, endLimit)
	s.anchor = 4
	h, ok, err := s.read(4, 4)
	if err != nil || !ok || string(h) != "ftyp" {
		return nil, err
	}
	r := mpReader{scope: s, containerEnd: endLimit, tracks: make(map[uint32]mpTrack)}
	end, prefix, ok := r.check()
	if r.err != nil {
		return nil, r.err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !ok {
		if r.limited {
			return s.result(8, "unbounded", r.why)
		}
		return s.result(8, "failed", "invalid MP4 framing, track tables or sample locations")
	}
	if prefix {
		return s.result(end, "prefix", "MP4 final boundary unknown; through the last referenced data or complete box")
	}
	for _, m := range r.media {
		limits.include(off+m.start, off+m.end)
	}
	return s.result(end, "structured", "MP4 box sizes, local sample descriptions and media offsets agree; no payload checksum")
}
