package lvm2

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

const InspectVersion = "lvm-inspect/2"
const maxHistory = 16 << 20
const maxObservation = 8 << 20

type scanner struct {
	groups      map[string]*c.LVMGroup
	remaining   int64
	reportBytes int
}

// Inspect reads LVM labels and referenced text records only, unless history
// explicitly requests a search of the verified circular metadata areas.
func Inspect(ctx context.Context, inputs map[string]content.View, opts c.LVMInspectOptions) (c.LVMInventory, error) {
	var inv c.LVMInventory
	if len(inputs) < 1 || len(inputs) > 256 || opts.Backup != "" && inputs[opts.Backup] == nil {
		return inv, c.ErrRange
	}
	s := scanner{groups: map[string]*c.LVMGroup{}, remaining: 64 << 20}
	var names []string
	for id := range inputs {
		names = append(names, id)
	}
	sort.Strings(names)
	for _, id := range names {
		if e := ctx.Err(); e != nil {
			return c.LVMInventory{}, e
		}
		v := inputs[id]
		if id == "" || len(id) > 256 || !utf8.ValidString(id) || strings.IndexByte(id, 0) >= 0 || v == nil {
			return inv, c.ErrGrant
		}
		d := v.Descriptor()
		if !d.Read.Valid() || d.Read.Offset != 0 {
			return inv, c.ErrRange
		}
		var x c.LVMInput
		var e error
		if id == opts.Backup {
			x, e = s.backup(ctx, id, v)
		} else {
			x, e = s.input(ctx, id, v, opts.History)
		}
		if e != nil {
			return c.LVMInventory{}, e
		}
		inv.Inputs = append(inv.Inputs, x)
	}
	for _, g := range s.groups {
		inv.Groups = append(inv.Groups, *g)
	}
	sort.Slice(inv.Groups, func(i, j int) bool {
		a, b := inv.Groups[i], inv.Groups[j]
		if a.ID != b.ID {
			return a.ID < b.ID
		}
		if a.Sequence != b.Sequence {
			return a.Sequence < b.Sequence
		}
		return a.Digest < b.Digest
	})
	bind(&inv)
	if b, e := json.Marshal(inv); e != nil || len(b) > maxObservation {
		return c.LVMInventory{}, c.ErrBudget
	}
	return inv, nil
}

func (s *scanner) input(ctx context.Context, id string, v content.View, history bool) (c.LVMInput, error) {
	size := v.Descriptor().Read.Length
	x := c.LVMInput{ID: id, Size: size, LabelSector: -1, Status: "unrecognized"}
	var labels []c.LVMInput
	for i := 0; i < 4 && int64(i+1)*sector <= size; i++ {
		b, ok, e := content.Exact(ctx, v, int64(i)*sector, sector)
		if e != nil {
			return x, e
		}
		if !ok {
			reason(&x.Issues, "unreadable label sector")
			x.Status = "unavailable"
			continue
		}
		if string(b[:8]) != "LABELONE" {
			continue
		}
		l, e := parseLabel(b, i)
		if e != nil {
			reason(&x.Issues, "invalid label checksum or geometry")
			x.Status = "invalid"
			continue
		}
		labels = append(labels, l)
	}
	if len(labels) > 1 {
		x.Status = "ambiguous"
		reason(&x.Issues, "multiple valid PV labels")
		return x, nil
	}
	if len(labels) == 0 {
		return x, nil
	}
	l := labels[0]
	l.ID, l.Size, l.Status, l.Issues = x.ID, size, "identified", x.Issues
	if l.DeviceBytes > size {
		reason(&l.Issues, "declared PV longer than available view")
	}
	for i := range l.Areas {
		a := &l.Areas[i]
		if !v.Descriptor().Read.Contains(a.Span) {
			a.Status = "unavailable"
			a.Reason = "metadata range outside view"
			continue
		}
		if e := s.area(ctx, v, &l, a, history); e != nil {
			return l, e
		}
	}
	return l, nil
}

func (s *scanner) read(ctx context.Context, v content.View, w c.Span) ([]byte, bool, error) {
	if w.Length > s.remaining {
		return nil, false, c.ErrBudget
	}
	s.remaining -= w.Length
	return content.Exact(ctx, v, w.Offset, w.Length)
}

func (s *scanner) area(ctx context.Context, v content.View, p *c.LVMInput, a *c.LVMArea, history bool) error {
	b, ok, e := s.read(ctx, v, c.Span{Offset: a.Offset, Length: 512})
	if e != nil {
		return e
	}
	if !ok {
		a.Status = "unavailable"
		a.Reason = "unreadable area header"
		return nil
	}
	a.Digest = digest(b)
	if !validHeader(b, a.Span) {
		a.Status = "invalid"
		a.Reason = badArea.Error()
		return nil
	}
	a.Status = "empty"
	seen := map[uint64]bool{}
	for i, kind := range []string{"commit", "precommit"} {
		at := 40 + 24*i
		off, n, crc, flags := u64(b, at), u64(b, at+8), u32(b, at+16), u32(b, at+20)
		if off == 0 && n == 0 && crc == 0 && flags == 0 {
			continue
		}
		seen[off] = true
		if flags&1 != 0 {
			kind = "ignored"
		}
		copy := c.LVMCopy{Kind: kind}
		copy.Ranges, e = ranges(a.Span, off, n)
		if e != nil || flags&^uint32(1) != 0 {
			copy.Status = "invalid"
			copy.Reason = "invalid circular range or flags"
		} else {
			var data []byte
			for _, part := range copy.Ranges {
				raw, ok, e := s.read(ctx, v, part)
				if e != nil {
					return e
				}
				if !ok {
					copy.Status = "unavailable"
					copy.Reason = "text range unreadable"
					break
				}
				data = append(data, raw...)
			}
			if copy.Status == "" {
				copy.Digest = digest(data)
				if checksum(data) != crc {
					copy.Status = "invalid"
					copy.Reason = "text checksum mismatch"
				} else if e := s.accept(p, &copy, data); e != nil {
					return e
				}
			}
		}
		a.Copies = append(a.Copies, copy)
		if i == 0 {
			a.Status = copy.Status
			if copy.Status == "verified" && copy.Kind == "ignored" {
				a.Status = "ignored"
			}
		}
	}
	if !bytes.Equal(b[88:112], make([]byte, 24)) {
		a.Status = "invalid"
		a.Reason = "additional unknown metadata location"
	}
	if history {
		return s.history(ctx, v, p, a, seen)
	}
	return nil
}

func (s *scanner) accept(p *c.LVMInput, cp *c.LVMCopy, data []byte) error {
	cp.Digest = digest(data)
	g, found := s.groups[cp.Digest]
	if !found {
		parsed, e := decodeVG(data)
		if e != nil {
			cp.Status = "invalid"
			cp.Reason = e.Error()
			return nil
		}
		if len(s.groups) >= 256 {
			return c.ErrBudget
		}
		parsed.Digest = cp.Digest
		b, e := json.Marshal(parsed)
		if e != nil {
			return e
		}
		s.reportBytes += len(b)
		if s.reportBytes > maxObservation {
			return c.ErrBudget
		}
		g = &parsed
		s.groups[cp.Digest] = g
	}
	cp.VG, cp.Sequence = g.ID, g.Sequence
	cp.Status = "verified"
	if cp.Kind == "backup" {
		cp.Status = "external"
		g.Backup = p.ID
		return nil
	}
	if cp.Kind == "history" {
		cp.Status = "unverified"
		cp.Reason = "unreferenced text without stored checksum"
		return nil
	}
	for _, pv := range g.PVs {
		if pv.ID == p.PV {
			return nil
		}
	}
	cp.Status = "foreign"
	cp.Reason = "record does not list this PV"
	return nil
}

// History records are observations only. Even if syntactically valid they
// cannot authenticate an old block mapping or prove availability of data.
func (s *scanner) history(ctx context.Context, v content.View, p *c.LVMInput, a *c.LVMArea, skip map[uint64]bool) error {
	if a.Length > maxHistory {
		return fmt.Errorf("%w: large metadata history area", c.ErrBudget)
	}
	b, ok, e := s.read(ctx, v, c.Span{Offset: a.Offset + 512, Length: a.Length - 512})
	if e != nil {
		return e
	}
	if !ok {
		reason(&p.Issues, "history not searched across unreadable area")
		return nil
	}
	ring := append(b, b[:min(len(b), maxText)]...)
	work := 0
	for at := 0; at < len(b); at += 512 {
		if e := ctx.Err(); e != nil {
			return e
		}
		off := uint64(at + 512)
		if skip[off] || !isNameChar(b[at]) {
			continue
		}
		tail := ring[at : at+min(len(b), maxText)]
		token := bytes.IndexByte(tail[:min(130, len(tail))], '{')
		if token <= 0 || !validName(strings.TrimSpace(string(tail[:token]))) {
			continue
		}
		end := bytes.IndexByte(tail, 0)
		if end < 0 {
			work += len(tail)
		} else {
			work += end + 1
		}
		if work > 4*len(b) {
			return c.ErrBudget
		}
		if end < 1 {
			continue
		}
		spans, e := ranges(a.Span, off, uint64(end+1))
		if e != nil {
			continue
		}
		cp := c.LVMCopy{Kind: "history", Ranges: spans}
		if e := s.accept(p, &cp, tail[:end+1]); e != nil {
			return e
		}
		if cp.Status != "unverified" {
			continue
		}
		if len(a.Copies) >= 64 {
			return c.ErrBudget
		}
		a.Copies = append(a.Copies, cp)
	}
	return nil
}

var errSelection = errors.New("ambiguous or uncommitted LVM2 mapping")

func committed(p c.LVMInput) []string {
	var list []string
	for _, a := range p.Areas {
		if a.Status != "verified" {
			continue
		}
		for _, cp := range a.Copies {
			if cp.Kind == "commit" && cp.Status == "verified" && !slices.Contains(list, cp.Digest) {
				list = append(list, cp.Digest)
			}
		}
	}
	return list
}

func (s *scanner) backup(ctx context.Context, id string, v content.View) (c.LVMInput, error) {
	w := v.Descriptor().Read
	cp := &c.LVMCopy{Kind: "backup", Ranges: []c.Span{w}}
	p := c.LVMInput{ID: id, Size: w.Length, Status: "backup", LabelSector: -1, Backup: cp}
	if w.Length > maxText {
		return p, c.ErrBudget
	}
	b, ok, e := s.read(ctx, v, w)
	if e != nil {
		return p, e
	}
	if !ok {
		cp.Status = "unavailable"
		cp.Reason = "incomplete backup"
		return p, nil
	}
	return p, s.accept(&p, cp, b)
}
