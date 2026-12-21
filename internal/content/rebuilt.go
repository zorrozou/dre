package content

import c "github.com/zorrozou/dre/internal/contracts"

// Reconstructed rejects a bare state flag or a partial proof. Only a
// storage-layer read can yield a parity result. Filesystem driver runs
// cannot manufacture this state. Every physical input must cover the
// entire corresponding logical interval.
func Reconstructed(e c.Extent) bool {
	d := e.Derivation
	if e.Decoding != nil || e.State != c.Rebuilt || !e.Span.Valid() || e.SourceID != "" || e.Physical != 0 || d == nil || d.View == "" || len(d.Inputs) < 2 || len(d.Inputs) > 256 {
		return false
	}
	if s := d.Stripe; s != nil {
		if s.Chunk <= 0 || s.Columns < 1 || s.Columns > len(d.Inputs) || !(c.Span{Offset: s.Logical, Length: e.Length}).Valid() || s.Number != s.Logical/s.Chunk/int64(s.Columns) || e.Length > s.Chunk-s.Logical%s.Chunk {
			return false
		}
	}
	var p, q, missing, target, ps, qs int
	for i, x := range d.Inputs {
		if x.Slot != i {
			return false
		}
		known := x.State == c.Data
		if known {
			if x.SourceID == "" || !(c.Span{Offset: x.Physical, Length: e.Length}).Valid() {
				return false
			}
		} else if x.State != c.Missing && x.State != c.Unreadable {
			return false
		}
		switch x.Role {
		case "p":
			ps++
			if known {
				p++
			}
		case "q":
			qs++
			if known {
				q++
			}
		case "target":
			if known {
				return false
			}
			target++
			missing++
		case "data":
			if !known {
				missing++
			}
		default:
			return false
		}
	}
	if d.Stripe != nil && d.Stripe.Columns != len(d.Inputs)-ps-qs {
		return false
	}
	if target != 1 || ps != 1 || qs > 1 || qs == 1 && len(d.Inputs) < 4 {
		return false
	}
	switch d.Method {
	case "raid-p":
		return missing == 1 && p == 1 && q == 0
	case "raid-q":
		return missing == 1 && p == 0 && q == 1
	case "raid-pq-checked":
		return missing == 1 && p == 1 && q == 1
	case "raid-pq":
		return missing == 2 && p == 1 && q == 1
	default:
		return false
	}
}
