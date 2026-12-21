// Package partition inventories disk layouts without opening paths or
// authorizing recovery. LBAs are relative to the beginning of the grant.
package partition

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"slices"
	"sort"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

var le = binary.LittleEndian

type disk struct {
	ctx    context.Context
	v      content.View
	bound  c.Span
	sector int64
}

func (d disk) span(lba, n uint64) (c.Span, bool) {
	maxBlocks := uint64((math.MaxInt64 - d.bound.Offset) / d.sector)
	if n == 0 || lba >= maxBlocks || n > maxBlocks-lba {
		return c.Span{}, false
	}
	return c.Span{Offset: d.bound.Offset + int64(lba)*d.sector, Length: int64(n) * d.sector}, true
}
func (d disk) part(index int, kind string, first, count uint64) (c.Partition, bool) {
	w, ok := d.span(first, count)
	if !ok {
		return c.Partition{}, false
	}
	p := c.Partition{Number: index, Type: kind, Declared: w}
	if w.Offset < d.bound.End() {
		p.Available = &c.Span{Offset: w.Offset, Length: min(w.Length, d.bound.End()-w.Offset)}
	}
	return p, true
}
func (d disk) read(lba uint64, n int64) ([]byte, bool, error) {
	if e := d.ctx.Err(); e != nil {
		return nil, false, e
	}
	w, ok := d.span(lba, 1)
	if !ok || n <= 0 || n > d.bound.End()-w.Offset {
		return nil, false, nil
	}
	return content.Exact(d.ctx, d.v, w.Offset, n)
}
func overlap(items []c.Partition) bool {
	ordered := slices.Clone(items)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].Declared.Offset < ordered[j].Declared.Offset })
	for i := 1; i < len(ordered); i++ {
		if ordered[i-1].Declared.End() > ordered[i].Declared.Offset {
			return true
		}
	}
	return false
}
func (d disk) usableLast() uint64 {
	if d.bound.Length < d.sector {
		return 0
	}
	return uint64(d.bound.Length/d.sector) - 1
}

// Inspect never elects a conflicting table by recency or by number of files.
// A missing protective MBR is reported but does not hide a verified GPT.
func Inspect(ctx context.Context, v content.View, unit int64, number int) (c.Layout, error) {
	out := c.Layout{Status: "unknown"}
	if v == nil || !v.Descriptor().Read.Valid() || number < 0 || number > 16384 || unit != 0 && unit != 512 && unit != 4096 {
		return out, c.ErrRange
	}
	d := disk{ctx, v, v.Descriptor().Read, unit}
	if d.sector == 0 {
		d.sector = 512
	}
	warn := func(reason string) {
		out.Issues = append(out.Issues, c.Finding{Check: "disk layout", Result: "incomplete", Reason: reason})
	}
	m, protect, err := d.mbr()
	if err != nil {
		return out, err
	}
	if m.Scheme != "" {
		out.Tables = append(out.Tables, m)
	}
	units := []int64{unit}
	if unit == 0 {
		units = []int64{512, 4096}
	}
	var valid []int
	sawGPT := false
	for _, u := range units {
		d.sector = u
		last := d.usableLast()
		if last < 2 {
			continue
		}
		loc := []uint64{1, last}
		for i := 0; i < len(loc); i++ {
			tab, other, e := d.gpt(loc[i])
			if e != nil {
				return out, e
			}
			if tab.Scheme == "" {
				continue
			}
			sawGPT = true
			if tab.Valid {
				if i == 0 && other < last && other > 1 {
					loc = append(loc, other)
				}
				valid = append(valid, len(out.Tables))
			}
			out.Tables = append(out.Tables, tab)
		}
	}
	chosen := -1
	conflict := false
	if len(valid) > 0 {
		chosen = valid[0]
		a := out.Tables[chosen]
		for _, index := range valid[1:] {
			b := out.Tables[index]
			if a.Sector != b.Sector || a.TableID != b.TableID || a.Role == b.Role {
				conflict = true
			}
		}
		if m.Scheme != "" {
			conflict = true
		}
		if len(valid) != 2 {
			warn("only one validated GPT copy")
		}
		if !protect {
			warn("protective MBR unavailable")
		}
		if len(valid) > 2 {
			conflict = true
		}
		if a.Sector > 0 && d.bound.Length%a.Sector != 0 {
			warn("non-integral final sector")
		}
		for _, t := range out.Tables {
			if t.Scheme == "gpt" && (!t.Valid || t.Role == "backup" && t.LBA+1 != uint64(d.bound.Length/t.Sector)) {
				warn("invalid or displaced GPT copy")
			}
		}
	} else if m.Valid && !protect && !sawGPT {
		chosen = 0
	} else {
		if m.Scheme != "" && (protect || sawGPT) {
			conflict = true
		}
		warn("no unambiguous valid table")
	}
	if conflict {
		out.Status = "conflict"
		warn("coexisting layouts disagree, automatic selection disabled")
		return out, nil
	}
	if chosen < 0 {
		return out, nil
	}
	t := out.Tables[chosen]
	out.Status = "consistent"
	truncated := false
	for _, p := range t.Partitions {
		if p.Available == nil || *p.Available != p.Declared {
			truncated = true
		}
		if p.Number == number && p.Available != nil {
			selected := p
			out.Selected = &selected
		}
	}
	if truncated {
		warn("one or more partitions extend beyond the authorized image")
	}
	if number != 0 && out.Selected == nil {
		warn(fmt.Sprintf("partition %d is absent or outside the grant", number))
	}
	if len(out.Issues) > 0 {
		out.Status = "degraded"
	}
	return out, nil
}

func Narrow(parent content.View, p c.Partition) (content.View, error) {
	if parent == nil || p.Available == nil || !p.Declared.Contains(*p.Available) || p.Available.Offset != p.Declared.Offset || !parent.Descriptor().Read.Contains(*p.Available) {
		return nil, c.ErrRange
	}
	w := *p.Available
	desc := c.ViewDescriptor{ID: fmt.Sprintf("%s-p%d", parent.Descriptor().ID, p.Number), Version: parent.Descriptor().Version, Kind: "partition", Read: w}
	return content.NewMapped(desc, []content.Segment{{Logical: w, State: c.Data, Physical: w.Offset, Parent: parent}})
}
