package iso9660

import (
	"context"
	"fmt"
	"strconv"

	media "github.com/zorrozou/dre/internal/media/iso9660"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/names"
	u "github.com/zorrozou/dre/pkg/usage"
)

type tree struct {
	*disk
	scanner
	desc          media.Descriptor
	mode          string
	system        []u.Claim
	claims        []u.Claim
	owners        []int
	continuations map[int64]bool
	ceClaims      []u.Claim
	components    int
	count         int
}
type directory struct {
	path  names.Path
	at, n int64
}

func (t *tree) reserve(off, n int64) {
	t.system = append(t.system, u.Claim{Member: t.m.ID, Span: f.Span{Offset: off, Length: rounded(n)}})
}
func rounded(n int64) int64 { return (n + block - 1) / block * block }

func (t *tree) tables(d media.Descriptor) error {
	for _, off := range []int64{d.Little, d.Big, d.OptionalLittle, d.OptionalBig} {
		if off == 0 {
			continue
		}
		if off < t.set.End || off > d.Size-rounded(d.Paths) {
			return f.ErrCorrupt
		}
		t.reserve(off, d.Paths)
	}
	return nil
}

// Reserve every known directory of the other namespace too. Its names
// never supply a parent or fill a gap in this tree. Either independent
// table can conservatively exclude blocks without granting a path.
func (t *tree) otherDirectories(ctx context.Context, other media.Descriptor) error {
	dirs, e := t.otherStarts(ctx, other)
	if e != nil {
		return e
	}
	for _, at := range dirs {
		if at == other.Root {
			t.reserve(at, other.RootBytes)
			continue
		}
		if e := t.reserveUnlinked(ctx, at); e != nil {
			return e
		}
	}
	return nil
}

func (t *tree) walk(ctx context.Context) error {
	t.reserve(0, t.set.End)
	if e := t.tables(t.set.Main); e != nil {
		return e
	}
	if t.set.Alternate != nil {
		if e := t.tables(*t.set.Alternate); e != nil {
			return e
		}
		other := t.set.Main
		if !t.desc.Joliet {
			other = *t.set.Alternate
		}
		if e := t.otherDirectories(ctx, other); e != nil {
			return e
		}
	}
	paths, e := t.paths(ctx)
	if e != nil {
		return e
	}
	byAddr := make(map[int64]entry, len(paths))
	for _, x := range paths {
		byAddr[x.at] = x
	}
	t.continuations = map[int64]bool{}
	root := t.desc.Root
	pending := map[int64]directory{root: {at: root, n: t.desc.RootBytes}}
	var used int64
	for _, item := range paths {
		if e := ctx.Err(); e != nil {
			return e
		}
		here, ok := pending[item.at]
		parent, known := pending[item.parent]
		if !ok || !known {
			// The path table names the directory but cannot authorize its subtree
			// on its own. Exclude its blocks and never fall back to a guessed path.
			if e := t.reserveUnlinked(ctx, item.at); e != nil {
				return e
			}
			t.note(t.mode, item.at, "parent did not establish directory identity")
			continue
		}
		used += here.n
		if used > 64<<20 || here.n > 16<<20 {
			return f.ErrBudget
		}
		t.reserve(here.at, here.n)
		children := make(map[int64]directory)
		before, claimed := len(t.objects), len(t.claims)
		if e := t.visit(ctx, here, parent, byAddr, pending, children); e != nil {
			if !damaged(e) {
				return e
			}
			// Never publish a partial directory before checking its final name,
			// parent and possible continuation. A sibling tree remains independent.
			clear(t.objects[before:])
			t.objects = t.objects[:before]
			t.claims = t.claims[:claimed]
			t.owners = t.owners[:claimed]
			t.note(t.mode, item.at, "directory incomplete, inconsistent or unsupported")
			continue
		}
		for at, child := range children {
			pending[at] = child
		}
	}
	return t.checkAllocations(ctx)
}
func (t *tree) reserveUnlinked(ctx context.Context, at int64) error {
	size := int64(block)
	h, e := t.read(ctx, at, 34)
	if e != nil && !damaged(e) {
		return e
	}
	if e == nil {
		n, a := media.Both32(h[10:])
		pos, b := media.Both32(h[2:])
		if a && b && pos*block == at && n > 0 && n%block == 0 && at <= t.desc.Size-n && h[25]&2 != 0 && h[32] == 1 && h[33] == 0 {
			size = n
		} else {
			t.note(t.mode, at, "unlinked directory size unavailable, only first block known")
		}
	} else {
		t.note(t.mode, at, "unlinked directory header unavailable, only first block known")
	}
	t.reserve(at, size)
	return nil
}
func (t *tree) visit(ctx context.Context, here, parent directory, byAddr map[int64]entry, pending, children map[int64]directory) error {
	buf, e := t.read(ctx, here.at, here.n)
	if e != nil {
		return e
	}
	rows, e := parseDirectory(ctx, buf, here.at, t.desc.Size)
	if e != nil {
		return e
	}
	t.count += len(rows)
	if t.count > 131072 {
		return f.ErrBudget
	}
	if rows[1].start != parent.at || rows[1].size != parent.n {
		return f.ErrCorrupt
	}
	if t.mode == "rock-ridge" {
		rootEntry, e := t.systemUse(ctx, rows[0].use)
		if e != nil {
			return e
		}
		if here.at == t.desc.Root && (!rootEntry.sp || !rootEntry.er) || rootEntry.kind != directoryMode {
			return f.ErrCorrupt
		}
	}
	labels := map[string]bool{}
	for rest := rows[2:]; len(rest) > 0; {
		row := rest[0]
		part := rest[:1]
		if !row.dir() {
			var ok bool
			part, ok = takeFile(rest)
			if !ok {
				return f.ErrCorrupt
			}
		}
		rest = rest[len(part):]
		if row.flags&4 != 0 {
			t.note(t.mode, row.at, "associated files not handled")
			continue
		}
		raw, enc, skip, e := t.name(ctx, part)
		if e != nil {
			return e
		}
		if skip {
			continue
		}
		if labels[raw] {
			return f.ErrCorrupt
		}
		labels[raw] = true
		path, ok := here.path.Append(raw, enc)
		if !ok {
			return f.ErrCorrupt
		}
		t.components += path.Cost()
		if t.components > 32<<20 {
			return f.ErrBudget
		}
		if row.dir() {
			child, ok := byAddr[row.start]
			_, covered := pending[row.start]
			_, repeated := children[row.start]
			if !ok || covered || repeated || child.parent != here.at || child.label != row.label {
				return f.ErrCorrupt
			}
			children[row.start] = directory{path: path, at: row.start, n: row.size}
		} else {
			if e := t.file(ctx, here.at, path, part); e != nil {
				return e
			}
		}
	}
	return nil
}

func ident(n int64) string { return strconv.FormatInt(n, 10) }

func (t *tree) file(ctx context.Context, parent int64, path names.Path, rows []record) error {
	id := f.Key{Volume: t.id, Tree: t.mode, Object: ident(rows[0].at)}
	var refs []f.PartRef
	source := make(map[string]record, len(rows))
	var size int64
	for _, r := range rows {
		if r.size == 0 {
			continue
		}
		if size > t.desc.Size-r.size {
			return f.ErrCorrupt
		}
		ref := f.PartRef{Source: ident(r.at), Span: f.Span{Offset: size, Length: r.size}}
		refs = append(refs, ref)
		source[ref.Source] = r
		size += r.size
		t.claims = append(t.claims, u.Claim{Member: t.m.ID, Span: f.Span{Offset: r.start, Length: rounded(r.size)}})
		t.owners = append(t.owners, len(t.objects))
	}
	o := f.Object{Key: id, Size: size, Status: f.Live, Links: []f.Link{f.Named(f.Link{Parent: ident(parent), Layer: t.mode, Proven: true, Visibility: f.Visible, Reason: "selected tree, paired path tables, directory and parent records"}, path)},
		Evidence: []f.Finding{{Check: "ISO 9660 " + t.mode, Result: "mapped", Reason: fmt.Sprintf("directory record byte %d, %d file sections in record order, no payload checksum", rows[0].at, len(rows))}}}
	if size == 0 && t.mode != "rock-ridge" {
		o.Evidence = append(o.Evidence, f.Finding{Check: "ISO 9660 object type", Result: "unknown", Reason: "zero-length record in the selected directory tree, another view may carry a special file type"})
	}
	if size > 0 {
		runs, e := f.JoinParts(ctx, id, f.Span{Length: size}, refs, func(_ context.Context, ref f.PartRef) (f.Part, error) {
			r, ok := source[ref.Source]
			if !ok || r.size != ref.Span.Length || r.label != rows[0].label {
				return f.Part{}, f.ErrCorrupt
			}
			run := f.Run{Span: ref.Span, Member: t.m.ID, Physical: r.start, State: f.Data}
			return f.Part{Owner: id, Ref: ref, Runs: []f.Run{run}}, nil
		})
		if e != nil {
			return e
		}
		o.Runs = runs
	}
	t.objects = append(t.objects, o)
	return nil
}

func (t *tree) checkAllocations(ctx context.Context) error {
	slots := []f.Slot{{ID: t.m.ID, Size: t.desc.Size}}
	// A single continuation block may store several disjoint records.
	// Do not let one continuation provide the identity for two objects.
	hits, e := u.FindOverlaps(ctx, slots, t.ceClaims)
	if e != nil {
		return e
	}
	if len(hits) > 0 {
		return f.ErrCorrupt
	}
	hits, e = u.FindOverlaps(ctx, slots, t.system)
	if e != nil {
		return e
	}
	if len(hits) > 0 {
		return f.ErrCorrupt
	}
	all := append(t.claims, t.system...)
	hits, e = u.FindOverlaps(ctx, slots, all)
	if e != nil {
		return e
	}
	bad := make([]bool, len(t.objects))
	for _, hit := range hits {
		if hit.Index >= len(t.owners) {
			continue
		}
		owner := t.owners[hit.Index]
		if !bad[owner] {
			t.note(t.mode, hit.Offset, "section collides with metadata or another allocation in this tree")
		}
		bad[owner] = true
	}
	keep := t.objects[:0]
	for i, o := range t.objects {
		if !bad[i] {
			keep = append(keep, o)
		}
	}
	clear(t.objects[len(keep):])
	t.objects = keep
	return nil
}
