package ledger

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"
	"math"

	c "github.com/zorrozou/dre/internal/contracts"
)

// A catalog is a collection of interleaved checksummed pages, a manifest,
// and a fixed trailer. Its external ID commits to the exact manifest and
// transitively to the location and full contents of every page.
const (
	rowsPerPage     = 4096
	groupWidth      = 80
	locationWidth   = 12
	maxManifest     = 8 << 20
	maxSourcesBytes = 2 << 20
	magic           = "DRECAT01"
	trailerSize     = len(magic) + 8
)

type Group struct {
	Key
	Copies, Jobs, Mapped, Structured, Verified, Original, Shared int
	FirstSource, FirstReceipt, Start                             int
}

func (g *Group) count(l, prev Location) {
	if g.Copies == 0 {
		g.FirstSource = l.Source
		g.FirstReceipt = l.Receipt
	}
	if g.Copies == 0 || prev.Source != l.Source {
		g.Jobs++
	}
	g.Copies++
	switch l.Flags & GradeMask {
	case Mapped:
		g.Mapped++
	case Structured:
		g.Structured++
	case Verified:
		g.Verified++
	}
	if l.Flags&Matched != 0 {
		g.Original++
	}
	if l.Flags&Shared != 0 {
		g.Shared++
	}
}

func putLocation(b []byte, l Location) {
	binary.BigEndian.PutUint32(b[:4], uint32(l.Source))
	binary.BigEndian.PutUint32(b[4:8], uint32(l.Receipt))
	b[8] = l.Flags
}
func getLocation(b []byte) Location {
	return Location{int(binary.BigEndian.Uint32(b[:4])), int(binary.BigEndian.Uint32(b[4:8])), b[8]}
}
func putGroup(b []byte, g Group) {
	putKey(b[:40], g.Key)
	for i, v := range [...]int{g.Copies, g.Jobs, g.Mapped, g.Structured, g.Verified, g.Original, g.Shared, g.FirstSource, g.FirstReceipt, g.Start} {
		binary.BigEndian.PutUint32(b[40+4*i:], uint32(v))
	}
}
func getGroup(b []byte) Group {
	g := Group{Key: getKey(b[:40])}
	for i, dst := range [...]*int{&g.Copies, &g.Jobs, &g.Mapped, &g.Structured, &g.Verified, &g.Original, &g.Shared, &g.FirstSource, &g.FirstReceipt, &g.Start} {
		*dst = int(binary.BigEndian.Uint32(b[40+4*i:]))
	}
	return g
}

type Info struct {
	Contents         int   `json:"contents"`
	ContentBytes     int64 `json:"content_bytes"`
	DuplicateGroups  int   `json:"duplicate_groups"`
	OriginalContents int   `json:"original_contents"`
	Whole            int   `json:"whole"`
	WholeBytes       int64 `json:"whole_bytes"`
	Labels           int64 `json:"labels"`
	DistinctLabels   int   `json:"distinct_labels"`
	Conflicts        int   `json:"conflicting_labels"`
}

func (v *Info) add(g Group) error {
	if g.Size < 0 || g.Copies < 1 || g.Copies > MaxRecords-v.Whole || g.Size > (math.MaxInt64-v.WholeBytes)/int64(g.Copies) {
		return c.ErrCorrupt
	}
	v.Whole += g.Copies
	v.WholeBytes += g.Size * int64(g.Copies)
	v.Contents++
	v.ContentBytes += g.Size
	if g.Copies > 1 {
		v.DuplicateGroups++
	}
	if g.Original > 0 {
		v.OriginalContents++
	}
	return nil
}

type pageRef struct {
	Offset int64  `json:"at"`
	SHA    string `json:"sha256"`
}
type directory struct {
	Format    string          `json:"format"`
	Info      Info            `json:"info"`
	Sources   json.RawMessage `json:"sources"`
	Groups    []pageRef       `json:"groups"`
	Locations []pageRef       `json:"locations"`
}

type pageBuffer struct {
	dst   *[]pageRef
	width int
	data  []byte
}

func buffer(refs *[]pageRef, width int) pageBuffer {
	return pageBuffer{dst: refs, width: width, data: make([]byte, 0, width*rowsPerPage)}
}

type pack struct {
	s                 *Stream
	out               io.Writer
	size              int64
	dir               directory
	groups, locations pageBuffer
	group             Group
	last              Location
	label             [32]byte
	owner             Key
	conflict          bool
}

func (p *pack) write(data []byte) error {
	if err := p.s.write(p.out, data); err != nil {
		return err
	}
	p.size += int64(len(data))
	return nil
}

func digest(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func (p *pack) flush(buf *pageBuffer) error {
	if len(buf.data) == 0 {
		return nil
	}
	*buf.dst = append(*buf.dst, pageRef{p.size, digest(buf.data)})
	if err := p.write(buf.data); err != nil {
		return err
	}
	buf.data = buf.data[:0]
	return nil
}

func (p *pack) next(buf *pageBuffer) ([]byte, error) {
	if len(buf.data) == cap(buf.data) {
		if err := p.flush(buf); err != nil {
			return nil, err
		}
	}
	n := len(buf.data)
	buf.data = buf.data[:n+buf.width]
	b := buf.data[n:]
	clear(b)
	return b, nil
}

func (p *pack) closeGroup() error {
	if p.group.Copies == 0 {
		return nil
	}
	if err := p.dir.Info.add(p.group); err != nil {
		return err
	}
	dst, err := p.next(&p.groups)
	if err != nil {
		return err
	}
	putGroup(dst, p.group)
	p.group = Group{}
	return nil
}
func (p *pack) emit(r *record) error {
	inf := &p.dir.Info
	switch r[0] {
	case 0:
		k := getKey(r[1:41])
		l := getLocation(r[41:53])
		if !l.valid() || inf.Labels != 0 {
			return c.ErrCorrupt
		}
		if p.group.Copies == 0 || k != p.group.Key {
			if p.group.Copies != 0 && !p.group.Key.before(k) {
				return c.ErrCorrupt
			}
			if err := p.closeGroup(); err != nil {
				return err
			}
			p.group = Group{Key: k, Start: inf.Whole}
		} else if !p.last.before(l) {
			return c.ErrCorrupt
		}
		p.group.count(l, p.last)
		p.last = l
		dst, err := p.next(&p.locations)
		if err != nil {
			return err
		}
		putLocation(dst, l)
	case 1:
		lab := [32]byte(r[1:33])
		owner := getKey(r[33:73])
		if inf.Labels == 0 || lab != p.label {
			if inf.Labels != 0 && bytes.Compare(p.label[:], lab[:]) >= 0 {
				return c.ErrCorrupt
			}
			inf.DistinctLabels++
			p.label, p.owner, p.conflict = lab, owner, false
		} else if !p.conflict && p.owner != owner {
			inf.Conflicts++
			p.conflict = true
		}
		inf.Labels++
	default:
		return c.ErrCorrupt
	}
	return nil
}

func (p *pack) finish(metadata json.RawMessage) (string, error) {
	p.dir.Format = magic
	p.dir.Sources = metadata
	p.groups = buffer(&p.dir.Groups, groupWidth)
	p.locations = buffer(&p.dir.Locations, locationWidth)
	if err := p.s.merge(p.emit); err != nil {
		return "", err
	}
	if err := p.closeGroup(); err != nil {
		return "", err
	}
	if err := p.flush(&p.groups); err != nil {
		return "", err
	}
	if err := p.flush(&p.locations); err != nil {
		return "", err
	}
	n := p.dir.Info
	if n.Whole != p.s.whole || n.WholeBytes != p.s.wholeBytes || n.Labels != p.s.labels {
		return "", c.ErrCorrupt
	}
	b, err := json.Marshal(p.dir)
	if err != nil {
		return "", err
	}
	if len(b) > maxManifest {
		return "", c.ErrBudget
	}
	if err := p.write(b); err != nil {
		return "", err
	}
	var trailer [trailerSize]byte
	binary.BigEndian.PutUint64(trailer[:8], uint64(len(b)))
	copy(trailer[8:], magic)
	if err := p.write(trailer[:]); err != nil {
		return "", err
	}
	return digest(b), nil
}
