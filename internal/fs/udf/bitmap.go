package udf

import (
	"context"

	"github.com/zorrozou/dre/pkg/cluster"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// ECMA-167 Space Bitmap Descriptor. In UDF, set bits mean free.
// The descriptor CRC may cover just the bit/byte counts. Check the
// closed integrity record's free count independently, and reserve each
// free run against file and metadata claims. This is not a data checksum.
func (d *disk) available(ctx context.Context) error {
	if d.bitmap.count == 0 {
		if d.free != 0 {
			return unsupported
		}
		return nil
	}
	b, e := d.descriptor(ctx, d.bitmap.start)
	if e != nil {
		return e
	}
	if h(b, 0) != 264 || len(b) != 24 || int64(w(b, 16)) != d.part.count {
		return f.ErrCorrupt
	}
	size := (d.part.count + 7) / 8
	if int64(w(b, 20)) != size || size+24 > d.bitmap.count*d.block {
		return f.ErrCorrupt
	}
	var total int64
	bitmap := cluster.Bitmap{WordBytes: 1, Order: cluster.LSB0}
	for at := int64(0); at < size; {
		take := min(1<<18, size-at)
		raw, e := exact(ctx, d.m, (d.part.start+d.bitmap.start)*d.block+24+at, take)
		if e != nil {
			return e
		}
		e = bitmap.Walk(ctx, raw, min(take*8, d.part.count-at*8), 262144, func(index, n int64, set bool) error {
			if !set {
				return nil
			}
			total += n
			return d.claim(at*8+index, n*d.block)
		})
		if e != nil {
			return e
		}
		at += take
	}
	if total != d.free {
		return f.ErrCorrupt
	}
	return nil
}
