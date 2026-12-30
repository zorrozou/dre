package graph

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"unicode/utf8"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/source"
)

// Prepare consults only filesystem metadata, then checks the entire graph
// using descriptors with no backing file handles.
func Prepare(spec *c.Storage, work, output string) (*c.Storage, []c.Origin, Result, error) {
	fail := func(e error) (*c.Storage, []c.Origin, Result, error) { return nil, nil, Result{}, e }
	if spec == nil || len(spec.Members) == 0 || len(spec.Members) > maxMembers {
		return fail(c.ErrRange)
	}
	g := &c.Storage{Members: append([]c.MemberSpec(nil), spec.Members...), Target: spec.Target}
	sort.Slice(g.Members, func(i, j int) bool { return g.Members[i].ID < g.Members[j].ID })
	var origins []c.Origin
	gaps := 0
	for i := range g.Members {
		m := &g.Members[i]
		if err := prepareCapture(m); err != nil {
			return fail(err)
		}
		if m.Role == "" {
			m.Role = "data"
		}
		if !validName(m.ID) || !validName(m.Role) || i > 0 && g.Members[i-1].ID == m.ID {
			return fail(fmt.Errorf("%w: invalid member identity or role", c.ErrGrant))
		}
		if m.MissingBytes != 0 {
			if m.MissingBytes < 0 || m.Device || m.Path != "" || m.Read != (c.Span{}) || len(m.Gaps) > 0 {
				return fail(c.ErrRange)
			}
			m.Gaps = nil
			continue
		}
		if !utf8.ValidString(m.Path) {
			return fail(c.ErrUnsafe)
		}
		o, err := source.InputMetadata(m.Path, m.Device)
		if err != nil {
			return fail(err)
		}
		if source.Inside(work, o.Path) || output != "" && source.Inside(output, o.Path) {
			return fail(c.ErrUnsafe)
		}
		m.Path = o.Path
		o.ID, o.Role = m.ID, m.Role
		origins = append(origins, o)
		if m.Read.Length == 0 && m.Read.Offset >= 0 && m.Read.Offset < o.Size {
			m.Read.Length = o.Size - m.Read.Offset
		}
		if !(c.Span{Length: o.Size}).Contains(m.Read) {
			return fail(c.ErrRange)
		}
		gaps += len(m.Gaps)
		if gaps > 4096 {
			return fail(c.ErrBudget)
		}
		m.Gaps, err = content.Normalize(m.Read, m.Gaps)
		if err != nil {
			return fail(err)
		}
	}
	if len(origins) == 0 {
		return fail(fmt.Errorf("%w: no readable storage inputs", c.ErrGrant))
	}
	if e := source.Distinct(origins); e != nil {
		return fail(e)
	}
	if e := normalizePorts(spec, g); e != nil {
		return fail(e)
	}
	g.Views = spec.Views
	r, e := bind(g, origins, nil, nil, 0, &Resolver{})
	if e != nil {
		return fail(e)
	}
	g.Views = r.Ordered
	return g, origins, r, nil
}

func bind(g *c.Storage, origins []c.Origin, files *source.Set, meter *content.Meter, chunk int64, resolver *Resolver) (Result, error) {
	inputs := map[string]content.View{}
	indexed := map[string]c.Origin{}
	for _, o := range origins {
		indexed[o.ID] = o
	}
	for _, m := range g.Members {
		d := c.ViewDescriptor{ID: m.ID, Kind: "member", Read: c.Span{Length: m.Read.Length}, Version: version(struct {
			Member c.MemberSpec
			Origin c.Origin
		}{m, indexed[m.ID]})}
		if m.MissingBytes > 0 {
			d.Kind = "missing"
			d.Read.Length = m.MissingBytes
			inputs[m.ID] = &absent{desc: d}
			continue
		}
		if files == nil {
			inputs[m.ID] = &View{desc: d}
			continue
		}
		raw := c.ViewDescriptor{ID: "physical/" + m.ID, Kind: "file", Read: m.Read, Version: d.Version}
		if m.Device {
			raw.Kind = "block"
		}
		v, e := content.NewMeteredSource(files.Reader(m.ID), m.ID, raw, m.Gaps, chunk, meter)
		if e != nil {
			return Result{}, e
		}
		sliced, e := content.NewMapped(d, []content.Segment{{Logical: d.Read, Parent: v, Physical: m.Read.Offset, State: c.Data}})
		if e != nil {
			return Result{}, e
		}
		inputs[m.ID] = &View{d, sliced}
	}
	return compose(inputs, g.Views, g.Target, g.Attachments, resolver)
}

func Grant(target content.View, w c.Span, gaps []c.Span) c.ViewDescriptor {
	d := target.Descriptor()
	grant := c.ViewDescriptor{ID: "grant/" + d.ID, Kind: "grant", Parents: []string{d.ID}, Read: w, Version: version(struct {
		Target string
		Read   c.Span
		Gaps   []c.Span
	}{d.Version, w, gaps})}
	for _, port := range Companions(target) {
		grant.Parents = append(grant.Parents, port.View)
		grant.Version = version(struct {
			Parent  string
			Binding c.Binding
			Version string
		}{grant.Version, port.Binding, port.Input.Descriptor().Version})
	}
	return grant
}

// Open binds the freshly validated physical set to the exact approved graph.
// The outer window never asks a lower layer to read a masked logical range.
func Open(p c.PlanSpec, files *source.Set, meter *content.Meter, resolver *Resolver) (content.View, error) {
	q := p.Request
	if q.Storage == nil {
		return content.NewMeteredSource(files.Reader(p.Origin.ID), p.Origin.ID, p.View, q.Gaps, int64(q.Window), meter)
	}
	r, e := bind(q.Storage, p.Origins, files, meter, int64(q.Window), resolver)
	if e != nil {
		return nil, e
	}
	d := Grant(r.Target, q.Read, q.Gaps)
	if !reflect.DeepEqual(p.Views, r.Descriptors) || !reflect.DeepEqual(p.View, d) {
		return nil, c.ErrIdentity
	}
	kind := r.Target.Descriptor().Kind
	if kind == "md-ceiling" || kind == "lvm-ceiling" {
		var selected struct {
			View   string
			Length int64
		}
		if kind == "md-ceiling" && len(resolver.Assemblies) > 0 {
			a := resolver.Assemblies[len(resolver.Assemblies)-1]
			selected.View, selected.Length = a.View, a.Length
		}
		if kind == "lvm-ceiling" && len(resolver.LVM) > 0 {
			a := resolver.LVM[len(resolver.LVM)-1]
			selected.View, selected.Length = a.View, a.Length
		}
		if selected.View != q.Storage.Target || q.Read.Offset >= selected.Length {
			return nil, c.ErrRange
		}
		if q.Read.End() == r.Target.Descriptor().Read.End() {
			q.Read.Length = selected.Length - q.Read.Offset
		}
		if !(c.Span{Length: selected.Length}).Contains(q.Read) {
			return nil, c.ErrRange
		}
		for _, gap := range q.Gaps {
			if !q.Read.Contains(gap) {
				return nil, c.ErrRange
			}
		}
		d.Read = q.Read
	}
	cursor := q.Read.Offset
	var parts []content.Segment
	keep := func(end int64) {
		if end > cursor {
			parts = append(parts, content.Segment{Logical: c.Span{Offset: cursor, Length: end - cursor}, Physical: cursor, State: c.Data, Parent: r.Target})
		}
	}
	for _, g := range q.Gaps {
		keep(g.Offset)
		parts = append(parts, content.Segment{Logical: g, State: c.Missing, Reason: "declared logical gap"})
		cursor = g.End()
	}
	keep(q.Read.End())
	v, e := content.NewMapped(d, parts)
	if e != nil {
		return nil, e
	}
	var scoped content.View = &View{d, v}
	if ports := Companions(r.Target); len(ports) > 0 {
		scoped = &bundle{View: scoped, companions: ports, siblings: SharedLVM(r.Target)}
	}
	return scoped, nil
}

type absent struct{ desc c.ViewDescriptor }

func (m *absent) Descriptor() c.ViewDescriptor { return m.desc }
func (m *absent) Read(ctx context.Context, w c.Span, emit func(content.Piece) error) error {
	if !m.desc.Read.Contains(w) {
		return c.ErrRange
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return emit(content.Piece{Extent: c.Extent{Span: w, SourceID: m.desc.ID, Physical: w.Offset, State: c.Missing, Reason: "missing member " + m.desc.ID}})
}
