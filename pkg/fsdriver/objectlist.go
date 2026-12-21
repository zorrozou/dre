package fsdriver

import (
	"context"
	"slices"
)

// BatchMode selects the stable page boundaries of an ObjectList. Changing
// modes in a driver can change checkpoints and requires a version review.
type BatchMode uint8

const (
	// ByReferences counts links and runs. The next page starts after an
	// object brings the page to at least 4096 entries or 64 objects.
	ByReferences BatchMode = iota
	// ByRuns preserves a page boundary based only on runs (ISO 9660).
	ByRuns
	// ByObjects limits only the count, to 128 (merged namespaces).
	ByObjects
)

// ObjectList is a Scanner for a bounded, fully enumerated directory or
// object catalog. The driver owns and freezes these inputs before Open
// returns. Next copies only its result, including nested mutable fields.
// Cursors are object counts, independent of the requested batch size.
// Streaming drivers that have to read metadata between calls implement
// their own Scanner or ScanFunc instead.
type ObjectList struct {
	Objects []Object
	Issues  []Finding
	Mode    BatchMode
}

var _ Scanner = ObjectList{}

func (list ObjectList) Next(ctx context.Context, cursor uint64, limit int) (Batch, error) {
	if ctx == nil {
		return Batch{}, ErrRange
	}
	if err := ctx.Err(); err != nil {
		return Batch{}, err
	}
	if cursor > uint64(len(list.Objects)) || limit <= 0 || list.Mode > ByObjects {
		return Batch{}, ErrRange
	}
	if len(list.Issues) > 128 {
		return Batch{}, ErrBudget
	}
	maximum := min(limit, 64)
	if list.Mode == ByObjects {
		maximum = min(limit, 128)
	}
	i := int(cursor)
	cost := 0
	// Bound amplification when many runs reference the same large Unit. Even
	// the shortest valid run or input needs over 32 bytes of the 16 MiB JSON
	// batch limit. The catalog still validates the actual serialized size.
	remaining := 1 << 19
	var batch Batch
	if list.Mode == ByObjects && list.Objects != nil {
		batch.Objects = make([]Object, 0, min(maximum, len(list.Objects)-i))
	}
	if cursor == 0 {
		batch.Issues = slices.Clone(list.Issues)
	}
	for i < len(list.Objects) && len(batch.Objects) < maximum && cost < 4096 {
		obj, err := copyObject(ctx, list.Objects[i], &remaining)
		if err != nil {
			return Batch{}, err
		}
		batch.Objects = append(batch.Objects, obj)
		if list.Mode != ByObjects {
			cost += len(obj.Runs)
			if list.Mode == ByReferences {
				cost += len(obj.Links)
			}
		}
		i++
	}
	batch.Next = uint64(i)
	batch.Done = i == len(list.Objects)
	return batch, nil
}

func copyObject(ctx context.Context, o Object, remaining *int) (Object, error) {
	if err := ctx.Err(); err != nil {
		return Object{}, err
	}
	if len(o.Runs) > 32768 || len(o.Links) > 1024 || len(o.Evidence) > 256 {
		return Object{}, ErrBudget
	}
	*remaining -= len(o.Runs) + len(o.Links) + len(o.Evidence)
	if *remaining < 0 {
		return Object{}, ErrBudget
	}
	if o.Fragment != nil {
		part := *o.Fragment
		o.Fragment = &part
	}
	o.Links = slices.Clone(o.Links)
	o.Evidence = slices.Clone(o.Evidence)
	o.Runs = slices.Clone(o.Runs)
	for i, r := range o.Runs {
		if i%128 == 0 {
			if e := ctx.Err(); e != nil {
				return Object{}, e
			}
		}
		if r.Unit == nil {
			continue
		}
		*remaining -= len(r.Unit.Inputs)
		if *remaining < 0 || len(r.Unit.Inputs) > 256 {
			return Object{}, ErrBudget
		}
		unit := *r.Unit
		unit.Inputs = slices.Clone(unit.Inputs)
		o.Runs[i].Unit = &unit
	}
	return o, nil
}
