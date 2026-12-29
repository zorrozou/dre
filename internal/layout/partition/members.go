package partition

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

// Discover creates bounded partition views only for tables that can be
// selected unambiguously. It does not probe a truncated member at a false
// end-of-device offset, use names/type hints as evidence or fall back to
// scanning the entire parent. An input may contain unrelated partitions.
func Discover(ctx context.Context, disks map[string]content.View, sector int64) ([]c.MemberDisk, map[string]content.View, error) {
	if len(disks) == 0 || len(disks) > 256 || sector != 0 && sector != 512 && sector != 4096 {
		return nil, nil, c.ErrRange
	}
	ids := make([]string, 0, len(disks))
	for id, v := range disks {
		if id == "" || len(id) > 256 || v == nil {
			return nil, nil, c.ErrGrant
		}
		w := v.Descriptor().Read
		if !w.Valid() || w.Offset != 0 {
			return nil, nil, c.ErrRange
		}
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var out []c.MemberDisk
	views := map[string]content.View{}
	type origin struct{ disk, part string }
	var keys []origin
	diskCount, partCount := map[string]int{}, map[string]int{}
	for i, id := range ids {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		v := disks[id]
		layout, err := Inspect(ctx, v, sector, 0)
		if err != nil {
			return nil, nil, err
		}
		// Bind even rejected alternatives and names for replay, without
		// copying untrusted names or entire tables to the public report.
		body, err := json.Marshal(layout)
		if err != nil {
			return nil, nil, err
		}
		h := sha256.Sum256(body)
		row := c.MemberDisk{ID: id, Size: v.Descriptor().Read.Length, Status: layout.Status, Digest: hex.EncodeToString(h[:]), Issues: layout.Issues}
		if layout.Status == "consistent" || layout.Status == "degraded" {
			for _, table := range layout.Tables {
				if !table.Valid {
					continue
				}
				row.Scheme, row.Sector = table.Scheme, table.Sector
				if len(table.Partitions) > 256-len(keys) {
					return nil, nil, c.ErrRange
				}
				diskID := ""
				if table.Scheme == "gpt" {
					diskID = table.DiskID
					diskCount[diskID]++
				}
				for _, p := range table.Partitions {
					if err := ctx.Err(); err != nil {
						return nil, nil, err
					}
					entry := c.MemberPartition{Number: p.Number, Span: p.Declared}
					if p.Available != nil && *p.Available == p.Declared {
						if !v.Descriptor().Read.Contains(p.Declared) {
							return nil, nil, c.ErrRange
						}
						entry.Input = fmt.Sprintf("d%03dp%05d", i, p.Number)
						if _, dup := views[entry.Input]; dup {
							return nil, nil, c.ErrGrant
						}
						d := c.ViewDescriptor{ID: entry.Input, Kind: "slice", Version: v.Descriptor().Version, Read: c.Span{Length: p.Declared.Length}}
						sub, e := content.NewMapped(d, []content.Segment{{Logical: d.Read, State: c.Data, Parent: v, Physical: p.Declared.Offset}})
						if e != nil {
							return nil, nil, e
						}
						views[entry.Input] = sub
					}
					keys = append(keys, origin{diskID, p.UUID})
					if p.UUID != "" {
						partCount[p.UUID]++
					}
					row.Partitions = append(row.Partitions, entry)
				}
				// Inspect accepts two copies only if sector, identities and the
				// entire partition array agree. Never submit both as separate disks.
				break
			}
		}
		out = append(out, row)
	}
	index := 0
	for _, d := range out {
		for i := range d.Partitions {
			k := keys[index]
			d.Partitions[i].PossibleClone = diskCount[k.disk] > 1 || partCount[k.part] > 1
			index++
		}
	}
	return out, views, nil
}
