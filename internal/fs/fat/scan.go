package fat

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf16"

	c "github.com/zorrozou/dre/pkg/cluster"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

const (
	maxClusters = 1 << 20
	maxFiles    = 1 << 17
	maxEntries  = 1 << 19
)

type file struct {
	contiguous              bool
	at                      int64
	parent                  *file
	name, alias, rawName    string
	dir, deleted, ambiguous bool
	depth                   int
	size, initialized       int64
	first                   uint64
	ids                     []uint64
	stop                    c.Stop
	skipped, conflicting    bool
}

type scanner struct {
	*volume
	nodes             []*file
	files             []*file
	owners            map[uint64]*file
	issues            []f.Finding
	clusters, entries int
}

func (s *scanner) note(pos int64, reason string) {
	if len(s.issues) >= 96 {
		return
	}
	s.issues = append(s.issues, f.Finding{Check: "allocation or directory", Result: "incomplete", Reason: fmt.Sprintf("member byte %d: %s", pos, reason)})
}

func (s *scanner) claim(n *file, id uint64) error {
	s.clusters++
	if s.clusters > maxClusters {
		return f.ErrBudget
	}
	if prev, ok := s.owners[id]; ok {
		if prev != nil {
			prev.conflicting = true
		}
		n.conflicting = true
		s.note(n.at, fmt.Sprintf("multiple live owners of cluster %d", id))
		s.owners[id] = nil
	} else {
		s.owners[id] = n
	}
	n.ids = append(n.ids, id)
	return nil
}

// Owners are gathered for all live objects before any deleted entry is
// considered. A free table slot cannot override a current directory claim.
func (s *scanner) live(ctx context.Context, n *file) error {
	if n.first == 0 && !n.dir && n.size == 0 {
		return nil
	}
	if !n.dir && n.size == 0 {
		n.skipped = true
		s.note(n.at, "empty file with nonempty allocation")
	}
	if s.ex != nil && n.dir && n.parent != nil && n.size%s.grid.Unit != 0 {
		s.note(n.at, "directory length not aligned")
		n.skipped = true
		return nil
	}
	if n.contiguous {
		return s.linear(ctx, n)
	}
	stop, err := s.grid.Walk(ctx, n.first, maxClusters, s.lookup, func(step c.Step) error {
		return s.claim(n, step.ID)
	})
	if err != nil {
		return err
	}
	n.stop = stop
	if stop.Status != c.End {
		s.note(n.at, fmt.Sprintf("cluster chain stopped at %d: %s", stop.At, stop.Status))
		if n.dir || stop.Status == c.Cycle || stop.Status == c.Outside {
			n.skipped = true
		}
	}
	if s.ex != nil && n.dir && n.parent != nil && n.size != int64(len(n.ids))*s.grid.Unit {
		s.note(n.at, "short or overlong exFAT directory chain")
		n.skipped = true
	}
	if !n.dir && n.size > 0 && int64(len(n.ids)) > (n.size-1)/s.grid.Unit+1 {
		n.skipped = true
		s.note(n.at, "chain extends past declared file")
	}
	return nil
}
func (s *scanner) readDirectory(ctx context.Context, n *file) ([]slot, error) {
	var entries []slot
	read := func(w f.Span) (bool, error) {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if w.Length%32 != 0 || w.Length > 16<<20 {
			return false, f.ErrRange
		}
		raw, ok, e := f.Exact(ctx, s.member.View, w.Offset, w.Length)
		if e != nil {
			return false, e
		}
		if !ok {
			n.ambiguous = true
			s.note(w.Offset, "directory bytes unavailable")
			return false, nil
		}
		for i := 0; i < len(raw); i += 32 {
			if raw[i] == 0 {
				return false, nil
			}
			s.entries++
			if s.entries > maxEntries {
				return false, f.ErrBudget
			}
			entries = append(entries, slot{w.Offset + int64(i), raw[i : i+32 : i+32]})
		}
		return true, nil
	}
	if n.parent == nil && s.fixed.Valid() {
		_, err := read(s.fixed)
		return entries, err
	}
	for _, id := range n.ids {
		if s.ex != nil && n.parent != nil {
			ok, err := s.exAvailable(ctx, id, false)
			if err != nil {
				return nil, err
			}
			if !ok {
				s.note(n.at, "unconfirmed exFAT directory allocation")
				n.skipped = true
				return nil, nil
			}
		}
		if s.owners[id] != n {
			s.note(n.at, "cross-linked directory")
			return nil, nil
		}
		w, err := s.grid.Range(id, 1)
		if err != nil {
			return nil, err
		}
		for off := w.Offset; off < w.End(); off += 1 << 20 {
			more, err := read(f.Span{Offset: off, Length: min(1<<20, w.End()-off)})
			if err != nil {
				return nil, err
			}
			if !more {
				return entries, nil
			}
		}
	}
	return entries, nil
}
func (d *volume) scan(ctx context.Context) (f.Scanner, error) {
	s, e := d.inventory(ctx)
	if e != nil {
		return nil, e
	}
	return s, nil
}
func (d *volume) inventory(ctx context.Context) (*scanner, error) {
	s := &scanner{volume: d, owners: map[uint64]*file{}}
	root := &file{dir: true, first: d.root}
	if d.ex != nil {
		for _, why := range d.ex.problems {
			s.note(0, why)
		}
	}
	s.nodes = []*file{root}
	for i := 0; i < len(s.nodes); i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n := s.nodes[i]
		if !n.dir {
			s.files = append(s.files, n)
		}
		if n.deleted {
			continue
		}
		if n != root || !s.fixed.Valid() {
			if err := s.live(ctx, n); err != nil {
				return nil, err
			}
		}
		if !n.dir || n.skipped || n.conflicting {
			continue
		}
		entries, err := s.readDirectory(ctx, n)
		if err != nil {
			return nil, err
		}
		if n == root && s.ex != nil {
			if err := s.bootstrap(ctx, n, entries); err != nil {
				if err != f.ErrCorrupt && err != f.ErrGap && err != f.ErrRange {
					return nil, err
				}
				s.note(0, "unavailable or inconsistent exFAT system files")
				return s, nil
			}
		}
		names := map[string]*file{}
		add := func(child file) error {
			if len(s.nodes) > maxFiles || n.depth >= 128 {
				return f.ErrBudget
			}
			child.depth = n.depth + 1
			child.parent = n
			if !child.deleted {
				for _, name := range []string{child.name, child.alias} {
					if name == "" {
						continue
					}
					var k string
					if s.ex != nil {
						// Re-encode the already strictly decoded component. The same
						// authenticated volume table defines both hashing and equality.
						raw := make([]byte, 0, len(name)*2)
						for _, w := range utf16.Encode([]rune(name)) {
							raw = le.AppendUint16(raw, w)
						}
						var ok bool
						k, ok = s.ex.order.Key(string(raw))
						if !ok {
							child.ambiguous = true
							continue
						}
					} else {
						k = strings.ToUpper(name)
					}
					if prev := names[k]; prev != nil && prev != &child {
						prev.ambiguous = true
						child.ambiguous = true
						s.note(child.at, "directory name collision")
					}
					names[k] = &child
				}
			}
			s.nodes = append(s.nodes, &child)
			return nil
		}
		if err := d.parseDirectory(entries, add, s.note); err != nil {
			return nil, err
		}
	}
	if d.discarded > 0 {
		s.note(0, "some allocation table headers or entries unavailable")
	}
	if d.divergent > 0 {
		s.note(0, "mirrored allocation table entries disagree")
	}
	return s, nil
}

func (s *scanner) Next(ctx context.Context, cursor uint64, limit int) (f.Batch, error) {
	var batch f.Batch
	if cursor > uint64(len(s.files)) || limit < 1 {
		return batch, f.ErrRange
	}
	if cursor == 0 {
		batch.Issues = s.issues
	}
	for i := int(cursor); i < len(s.files) && len(batch.Objects) < min(limit, 64); i++ {
		if err := ctx.Err(); err != nil {
			return f.Batch{}, err
		}
		o, e := s.object(ctx, s.files[i])
		if e != nil {
			return f.Batch{}, e
		}
		batch.Objects = append(batch.Objects, o)
	}
	batch.Next = cursor + uint64(len(batch.Objects))
	batch.Done = batch.Next == uint64(len(s.files))
	return batch, nil
}

func (n *file) paths() ([]f.Link, bool) {
	var parts []string
	known := !n.ambiguous
	for a := n.parent; a != nil; a = a.parent {
		if a.conflicting || a.skipped {
			return nil, false
		}
		if a.parent == nil {
			if a.ambiguous {
				known = false
			}
			continue
		}
		if a.name == "" || a.ambiguous {
			known = false
		}
		parts = append(parts, a.name)
	}
	if !known {
		return nil, true
	}
	for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
		parts[i], parts[j] = parts[j], parts[i]
	}
	var links []f.Link
	for _, name := range []string{n.name, n.alias} {
		if name == "" || len(links) > 0 && name == n.name {
			continue
		}
		p := strings.Join(append(parts, name), "/")
		if !f.ValidText(p, 4096) {
			continue
		}
		link := f.Link{Path: p, Parent: strconv.FormatInt(n.parent.at, 10), Visibility: f.Visible, Proven: true, Reason: "active directory records, name and ancestor checks"}
		if n.deleted {
			link.Proven = false
			link.Visibility = f.Deleted
			link.Reason = "inactive directory records, historical parent and name not proven"
		}
		links = append(links, link)
	}
	return links, true
}
