package dre

import "context"

type inventoryLabel struct{ path, stream string }

type inventoryEntry struct {
	InventoryGroup
	lastSource int
}

// A stable first-encounter order avoids both a global sort and retaining any
// source's candidate list. A negative label owner records one conflict, even
// if the same label is used by many other contents later.
type memoryInventory struct {
	keys       map[versionContent]int
	entries    []inventoryEntry
	labels     map[inventoryLabel]int
	current    int
	labelBytes int
	conflicts  int
}

func newMemoryInventory() *memoryInventory {
	return &memoryInventory{keys: make(map[versionContent]int), labels: make(map[inventoryLabel]int), current: -1}
}

func (a *memoryInventory) whole(source, receipt int, r *Receipt, grade string, original, shared bool) error {
	k := versionContent{size: r.Logical.Length, digest: r.SHA256}
	i, ok := a.keys[k]
	if !ok {
		i = len(a.entries)
		if i >= MaxInventoryGroups {
			return ErrBudget
		}
		a.keys[k] = i
		a.entries = append(a.entries, inventoryEntry{InventoryGroup: InventoryGroup{SHA256: k.digest, Size: k.size, FirstSource: source, FirstReceipt: receipt}, lastSource: -1})
	}
	a.current = i
	e := &a.entries[i]
	if e.lastSource != source {
		e.lastSource = source
		e.Jobs++
	}
	e.Copies++
	if original {
		e.OriginalMatches++
	}
	if shared {
		e.SharedMapping++
	}
	switch grade {
	case "verified":
		e.Verified++
	case "structured":
		e.Structured++
	case "mapped":
		e.Mapped++
	default:
		return ErrCorrupt
	}
	return nil
}

func (a *memoryInventory) label(path, stream string) error {
	if a.current < 0 {
		return ErrCorrupt
	}
	k := inventoryLabel{path, stream}
	prev, ok := a.labels[k]
	if !ok {
		n := len(path) + len(stream)
		if len(a.labels) >= MaxInventoryLabels || n > MaxInventoryLabelBytes-a.labelBytes {
			return ErrBudget
		}
		a.labelBytes += n
		a.labels[k] = a.current
	} else if prev >= 0 && prev != a.current {
		a.labels[k] = -1
		a.conflicts++
	}
	return nil
}

func (a *memoryInventory) page(ctx context.Context, q InventoryQuery, p *InventoryPage) error {
	p.DistinctLabels = len(a.labels)
	p.Conflicts = a.conflicts
	for i := range a.entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		e := &a.entries[i]
		p.Contents++
		p.ContentBytes += e.Size
		if e.OriginalMatches > 0 {
			p.OriginalContents++
		}
		if e.Copies > 1 {
			p.DuplicateGroups++
		} else if q.DuplicatesOnly {
			continue
		}
		if !q.Summary && p.Rows >= q.Offset && len(p.Items) < q.Limit {
			p.Items = append(p.Items, e.InventoryGroup)
		}
		p.Rows++
	}
	p.ExtraBytes = p.Totals.WholeBytes - p.ContentBytes
	p.ExtraCopies = p.Totals.Whole - p.Contents
	if !q.Summary && len(p.Items) > 0 && p.Rows-q.Offset > len(p.Items) {
		p.Next = q.Offset + len(p.Items)
	}
	return nil
}
