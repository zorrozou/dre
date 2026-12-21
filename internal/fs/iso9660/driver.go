// Package iso9660 reads one read-only ECMA-119 volume. The primary,
// Joliet and Rock Ridge directory views have distinct identities, even
// when their files refer to the very same blocks.
package iso9660

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"

	media "github.com/zorrozou/dre/internal/media/iso9660"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

const block = media.Block

type Driver struct{ modes []string }

func (Driver) Spec() f.Spec         { return f.Spec{Name: "iso9660", Version: "1"} }
func (Driver) Features() f.Features { return f.Features{Live: true} }
func (Driver) Methods() []string    { return []string{"primary", "joliet", "rock-ridge"} }
func (d Driver) SelectMethods(methods []string) (f.Driver, error) {
	if len(methods) < 1 {
		return nil, f.ErrRange
	}
	for i, m := range methods {
		if !slices.Contains(d.Methods(), m) || slices.Contains(methods[:i], m) {
			return nil, f.ErrRange
		}
	}
	d.modes = slices.Clone(methods)
	slices.Sort(d.modes)
	return d, nil
}

type disk struct {
	set media.Set
	id  string
	m   f.Member
}

func probe(ctx context.Context, v f.Volume) (*disk, f.Probe, error) {
	p := f.Probe{Reason: "no supported ISO 9660 primary descriptor set"}
	if e := ctx.Err(); e != nil {
		return nil, p, e
	}
	m, e := v.Single()
	if e != nil {
		return nil, p, e
	}
	h := sha256.New()
	set, ok, e := media.Open(func(off, n int64) ([]byte, bool, error) {
		b, ok, e := f.Exact(ctx, m.View, off, n)
		if ok && e == nil {
			h.Write(b)
		}
		return b, ok, e
	}, m.Size)
	if e != nil || !ok {
		return nil, p, e
	}
	d := &disk{m: m, set: set, id: fmt.Sprintf("iso9660-%x", h.Sum(nil))}
	p = f.Probe{Matched: true, VolumeID: d.id, BlockSize: block, Reason: "ISO 9660 primary descriptor, both byte orders, bounded path tables, root and terminator"}
	return d, p, nil
}
func (Driver) Probe(ctx context.Context, v f.Volume) (f.Probe, error) {
	_, p, e := probe(ctx, v)
	return p, e
}
func (Driver) Anchor() ([]byte, int64) { return []byte(media.Signature), media.Primary }
func (Driver) Locate(ctx context.Context, v f.Volume) (int64, error) {
	d, p, e := probe(ctx, v)
	if d == nil || !p.Matched || e != nil {
		return 0, e
	}
	return d.set.Main.Size, nil
}

func (d *disk) read(ctx context.Context, off, n int64) ([]byte, error) {
	if n < 1 || off < 0 || off > d.set.Main.Size-n {
		return nil, f.ErrCorrupt
	}
	b, ok, e := f.Exact(ctx, d.m.View, off, n)
	if e != nil {
		return nil, e
	}
	if !ok {
		return nil, f.ErrGap
	}
	return b, nil
}

func damaged(e error) bool { return errors.Is(e, f.ErrGap) || errors.Is(e, f.ErrCorrupt) }

type scanner struct {
	objects []f.Object
	issues  []f.Finding
}

func (s *scanner) note(area string, off int64, why string) {
	if len(s.issues) < 64 {
		s.issues = append(s.issues, f.Finding{Check: "ISO 9660 " + area, Result: "unavailable", Reason: fmt.Sprintf("byte %d, %s", off, why)})
	}
}

func (cfg Driver) Open(ctx context.Context, v f.Volume, p f.Probe) (f.Scanner, error) {
	d, check, e := probe(ctx, v)
	if e != nil {
		return nil, e
	}
	if d == nil || check != p {
		return nil, f.ErrCorrupt
	}
	out := &scanner{}
	modes := cfg.modes
	if len(modes) == 0 {
		modes = []string{"primary"}
	}
	for _, mode := range modes {
		desc := d.set.Main
		if mode == "joliet" {
			if d.set.Alternate == nil {
				out.note(mode, media.Primary, "no Joliet supplementary tree")
				continue
			}
			desc = *d.set.Alternate
		}
		t := &tree{disk: d, desc: desc, mode: mode}
		if e := t.walk(ctx); e != nil {
			if !damaged(e) {
				return nil, e
			}
			out.note(mode, desc.Root, "unavailable or inconsistent path table, directory or ownership")
			continue
		}
		out.objects = append(out.objects, t.objects...)
		for _, x := range t.issues {
			if len(out.issues) < 128 {
				out.issues = append(out.issues, x)
			}
		}
	}
	return out, nil
}

func (s *scanner) Next(ctx context.Context, cursor uint64, limit int) (f.Batch, error) {
	if e := ctx.Err(); e != nil {
		return f.Batch{}, e
	}
	if limit < 1 || cursor > uint64(len(s.objects)) {
		return f.Batch{}, f.ErrRange
	}
	batch := f.Batch{}
	if cursor == 0 {
		batch.Issues = slices.Clone(s.issues)
	}
	i := int(cursor)
	runs := 0
	for i < len(s.objects) && i-int(cursor) < min(limit, 64) && runs < 4096 {
		o := s.objects[i]
		batch.Objects = append(batch.Objects, o)
		runs += len(o.Runs)
		i++
	}
	batch.Next = uint64(i)
	batch.Done = i == len(s.objects)
	return batch, nil
}
