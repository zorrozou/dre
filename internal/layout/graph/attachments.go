package graph

import (
	"fmt"
	"slices"
	"sort"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

// Attachment is an independently authorized input to a filesystem driver.
// Do not append companions to the logical address space of the primary.
type Attachment struct {
	c.Binding
	Input content.View
}

type bundle struct {
	content.View
	companions []Attachment
	siblings   bool
}

func SharedLVM(v content.View) bool {
	b, ok := v.(*bundle)
	return ok && b.siblings
}

func Companions(v content.View) []Attachment {
	b, ok := v.(*bundle)
	if !ok {
		return nil
	}
	return slices.Clone(b.companions)
}

func normalizePorts(spec *c.Storage, g *c.Storage) error {
	if len(spec.Attachments) >= maxMembers {
		return c.ErrBudget
	}
	if len(spec.Attachments) == 0 {
		return nil
	}
	ports := slices.Clone(spec.Attachments)
	sort.Slice(ports, func(i, j int) bool { return ports[i].ID < ports[j].ID })
	seen := map[string]bool{spec.Target: true}
	for i, p := range ports {
		if !validName(p.ID) || !validName(p.Role) || !validName(p.View) || p.ID == "data" || i > 0 && ports[i-1].ID == p.ID || seen[p.View] {
			return fmt.Errorf("%w: invalid or duplicate attached member", c.ErrGrant)
		}
		seen[p.View] = true
	}
	g.Attachments = ports
	return nil
}

// Keep the primary range grant impermeable. An additional unrestricted root
// over the same ancestor could otherwise bypass --read or a masked region.
func attach(target content.View, ports []c.Binding, all map[string]content.View, defs map[string]c.LayerSpec, resolver *Resolver) (content.View, error) {
	if len(ports) == 0 {
		return target, nil
	}
	primary := target.Descriptor().ID
	roots := []string{primary}
	for _, p := range ports {
		roots = append(roots, p.View)
	}
	owners, e := siblingGroups(roots, defs, all, resolver)
	if e != nil {
		return nil, e
	}
	seen := map[string]string{}
	var visit func(string, string) error
	visit = func(id string, consumer string) error {
		if prior := seen[id]; prior != "" {
			if prior != consumer {
				return fmt.Errorf("%w: attached views share input %s", c.ErrGrant, id)
			}
			return nil
		}
		seen[id] = consumer
		v := all[id]
		if v == nil {
			return c.ErrGrant
		}
		for _, in := range v.Descriptor().Parents {
			if e := visit(in, consumer); e != nil {
				return e
			}
		}
		return nil
	}
	if target.Descriptor().Kind == "missing" {
		return nil, fmt.Errorf("%w: choose an available primary member", c.ErrGrant)
	}
	if e := visit(primary, owners[primary]); e != nil {
		return nil, e
	}
	b := &bundle{View: target}
	for _, port := range ports {
		if owners[port.View] != port.View {
			b.siblings = true
		}
		if e := visit(port.View, owners[port.View]); e != nil {
			return nil, e
		}
		b.companions = append(b.companions, Attachment{port, all[port.View]})
	}
	return b, nil
}
