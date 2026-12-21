// Package pdf finds structurally supported byte ranges in PDF revisions.
// It never renders pages, follows URLs, opens attachments or runs actions.
package pdf

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"slices"
	"sort"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
)

func Header(b []byte) bool {
	return len(b) >= 9 && string(b[:5]) == "%PDF-" && b[6] == '.' && (b[5] == '1' && b[7] >= '0' && b[7] <= '7' || b[5] == '2' && b[7] == '0') && (b[8] == '\r' || b[8] == '\n')
}

type document struct {
	ctx                         context.Context
	v                           content.View
	base, limit, left, metadata int64
	prev, end, size             int64
	root                        value
	rows                        map[int64]entry
}

func (d *document) read(at, n int64) ([]byte, bool, error) {
	if at < 0 || n < 1 || at > d.limit || n > d.limit-at {
		return nil, false, nil
	}
	return content.Exact(d.ctx, d.v, d.base+at, n)
}
func (d *document) section(at, stop int64) (section, int64, bool, error) {
	n := min(maxSection, stop-at)
	if n <= 0 || n > d.metadata {
		return section{}, 0, false, nil
	}
	// Reject unrelated trailers before reading the whole proposed
	// directory. Consecutive PDFs need not have similar lengths.
	probe, ok, e := d.read(at, min(5, n))
	if e != nil || !ok || !bytes.HasPrefix(probe, []byte("xref")) && (probe[0] < '0' || probe[0] > '9') {
		return section{}, 0, false, e
	}
	d.metadata -= n
	b, ok, e := d.read(at, n)
	if e != nil || !ok {
		return section{}, 0, false, e
	}
	x, p, ok := parseSection(b, &d.left)
	if ok && x.stream {
		if row, found := x.rows[x.object]; found {
			ok = row.kind == 1 && row.at == at && row.gen == x.generation
		} else {
			// Some incremental writers omit this one row. Never silently
			// repair the claimed object table or discard an older revision.
			x.missingSelf = true
		}
	}
	return x, at + int64(p), ok, nil
}

// Interpret the short startxref/offset/%%EOF sequence. A terminator
// embedded in a stream cannot itself establish a document boundary.
func (d *document) trailer(footer int64) (ref, start, end int64, err error) {
	if footer < 25 || footer > d.limit-5 {
		return
	}
	at := max(int64(0), footer-96)
	b, ok, err := d.read(at, footer-at+5)
	if err != nil || !ok || !bytes.HasSuffix(b, []byte("%%EOF")) {
		return
	}
	b = b[:len(b)-5]
	i := bytes.LastIndex(b, []byte("startxref"))
	if i < 1 || b[i-1] != '\r' && b[i-1] != '\n' {
		return
	}
	horizontal := func(l *lexer) {
		for l.p < len(l.b) && (l.b[l.p] == ' ' || l.b[l.p] == '\t') {
			l.p++
		}
	}
	l := lexer{b: b, p: i + 9}
	horizontal(&l)
	if !l.eol() {
		return
	}
	horizontal(&l)
	if l.p == len(b) || b[l.p] < '0' || b[l.p] > '9' {
		return
	}
	n := l.number()
	horizontal(&l)
	if n < 9 || n >= at+int64(i) || !l.eol() || l.p != len(b) {
		return
	}
	end = footer + 5
	if end < d.limit {
		ch, ok, e := d.read(end, 1)
		if e != nil {
			return 0, 0, 0, e
		}
		if ok && (ch[0] == '\r' || ch[0] == '\n') {
			end++
			if ch[0] == '\r' && end < d.limit {
				ch, ok, e = d.read(end, 1)
				if e != nil {
					return 0, 0, 0, e
				}
				if ok && ch[0] == '\n' {
					end++
				}
			}
		}
	}
	return n, at + int64(i), end, nil
}

func (d *document) linearized(ref, end int64) (bool, error) {
	b, ok, e := d.read(0, min(ref, 4096))
	if e != nil || !ok {
		return false, e
	}
	l := lexer{b: b}
	if l.number() <= 0 || l.number() != 0 || !l.word("obj") {
		return false, nil
	}
	v := l.parse(0)
	return v.kind == "dict" && v.dict.number("/Linearized", 0) == 1 && v.dict.number("/L", 0) == end && l.word("endobj"), nil
}

func (d *document) verify(x section, stop int64) (value, bool, error) {
	if x.size < d.size || len(x.rows)+len(d.rows) > 2*maxEntries {
		return value{}, false, nil
	}
	get := func(id int64) entry {
		z, ok := x.rows[id]
		if !ok {
			z = d.rows[id]
		}
		return z
	}
	root := x.root
	if root.kind == "" {
		root = d.root
	}
	rz := get(root.n)
	if root.kind != "ref" || root.n >= x.size || rz.kind == 0 || rz.kind == 1 && root.g != rz.gen || rz.kind == 2 && root.g != 0 {
		return value{}, false, nil
	}
	if d.prev == 0 {
		if z, ok := x.rows[0]; !ok || z.kind != 0 {
			return value{}, false, nil
		}
	}
	// Rejection and read accounting must not depend on Go map order.
	for _, id := range slices.Sorted(maps.Keys(x.rows)) {
		z := x.rows[id]
		if id >= x.size {
			return value{}, false, nil
		}
		switch z.kind {
		case 1:
			if z.at < 9 || z.at >= stop {
				return value{}, false, nil
			}
			b, ok, e := d.read(z.at, min(int64(48), stop-z.at))
			if e != nil || !ok {
				return value{}, false, e
			}
			l := lexer{b: b}
			if b[0] < '0' || b[0] > '9' || l.number() != id || l.number() != z.gen || !l.word("obj") {
				return value{}, false, nil
			}
		case 2:
			if z.at >= x.size || get(z.at).kind != 1 {
				return value{}, false, nil
			}
		}
	}
	return root, true, nil
}

// A linearized first-page table can point forward at the main table.
// The linearization dictionary length, both disjoint sections and the
// final trailer have to agree. Never accept its startxref 0 placeholder.
func (d *document) next(ref, start, end int64) (string, bool, error) {
	if ref < d.end {
		return "", false, nil
	}
	x, after, ok, e := d.section(ref, start)
	if e != nil || !ok {
		return "", false, e
	}
	label := "classic table"
	if x.stream {
		label = "cross-reference stream"
	}
	if x.prev > ref {
		if d.prev != 0 || x.prev >= start || x.prev < after {
			return "", false, nil
		}
		ok, e = d.linearized(ref, end)
		if e != nil || !ok {
			return "", false, e
		}
		y, last, ok, e := d.section(x.prev, start)
		if e != nil || !ok || last != start || y.prev != 0 || y.size > x.size {
			return "", false, e
		}
		for id, z := range y.rows {
			if _, dup := x.rows[id]; dup {
				return "", false, nil
			}
			x.rows[id] = z
		}
		label = "linearized " + label
		x.missingSelf = x.missingSelf || y.missingSelf
	} else if after != start || x.prev != d.prev {
		return "", false, nil
	}
	if x.missingSelf {
		label += " (missing self-entry)"
	}
	root, ok, e := d.verify(x, start)
	if e != nil || !ok {
		return "", false, e
	}
	for id, z := range x.rows {
		d.rows[id] = z
	}
	d.root, d.size, d.prev, d.end = root, x.size, ref, end
	return label, true, nil
}

func Check(ctx context.Context, v content.View, off int64, feet []int64, q c.Request) ([]validate.Match, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if v == nil || q.MaxRecord < 1 || q.MaxExpanded < 1 {
		return nil, c.ErrRange
	}
	w := v.Descriptor().Read
	if !w.Valid() || off < w.Offset || off >= w.End() {
		return nil, c.ErrRange
	}
	d := document{ctx: ctx, v: v, base: off, limit: min(q.MaxRecord, w.End()-off), left: q.MaxExpanded, metadata: 32 << 20, rows: map[int64]entry{}}
	b, ok, e := d.read(0, 9)
	if e != nil || !ok || !Header(b) {
		return nil, e
	}
	codec := "pdf-" + string(b[5:8])
	var versions []validate.Match
	first := sort.Search(len(feet), func(i int) bool { return feet[i] >= off })
	for i := first; i < len(feet); i++ {
		pos := feet[i]
		if pos < off || pos-off > d.limit-5 {
			break
		}
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		if i-first >= 512 || len(versions) >= 64 {
			if len(versions) > 0 {
				versions[len(versions)-1].Reason += ", additional tails beyond search limit"
			}
			break
		}
		ref, start, end, e := d.trailer(pos - off)
		if e != nil {
			return nil, e
		}
		if ref == 0 {
			continue
		}
		label, ok, e := d.next(ref, start, end)
		if e != nil {
			return nil, e
		}
		if !ok {
			continue
		}
		n := len(versions) + 1
		why := fmt.Sprintf("PDF revision %d, %s at %d, indexed object headers and trailer agree, no page or stream integrity claim", n, label, ref)
		versions = append(versions, validate.Match{End: off + end, Codec: codec, Revision: n, Result: "structured", Reason: why})
	}
	if len(versions) != 0 {
		return versions, nil
	}
	return []validate.Match{{End: off + 9, Codec: codec, Result: "unbounded", Reason: "no supported PDF trailer and cross-reference chain within limits"}}, nil
}
