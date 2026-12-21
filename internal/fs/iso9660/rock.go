package iso9660

import (
	"bytes"
	"context"
	"strings"

	media "github.com/zorrozou/dre/internal/media/iso9660"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"github.com/zorrozou/dre/pkg/names"
	u "github.com/zorrozou/dre/pkg/usage"
)

const (
	directoryMode = 0040000
	fileMode      = 0100000
)

type systemUse struct {
	sp, er bool
	kind   int64
	alt    string
	skip   bool
}

func (t *tree) name(ctx context.Context, parts []record) (string, names.Encoding, bool, error) {
	first := parts[0]
	if t.mode == "joliet" {
		if len(first.label)%2 != 0 {
			return "", names.UTF16BE, false, f.ErrCorrupt
		}
		return first.label, names.UTF16BE, false, nil
	}
	if t.mode == "primary" {
		return first.label, names.Bytes, false, nil
	}
	var label string
	for i, part := range parts {
		meta, e := t.systemUse(ctx, part.use)
		if e != nil {
			return "", names.Bytes, false, e
		}
		if meta.sp || meta.er || meta.kind == 0 {
			return "", names.Bytes, false, f.ErrCorrupt
		}
		if meta.skip || meta.kind != fileMode && meta.kind != directoryMode {
			t.note(t.mode, part.at, "non-regular or encoded ISO entry")
			return "", names.Bytes, true, nil
		}
		if part.dir() != (meta.kind == directoryMode) {
			return "", names.Bytes, false, f.ErrCorrupt
		}
		name := meta.alt
		if name == "" {
			name = part.label
		}
		if i > 0 && name != label {
			return "", names.Bytes, false, f.ErrCorrupt
		}
		label = name
	}
	return label, names.Bytes, false, nil
}

// Decode only the SUSP fields necessary for RRIP file and name evidence.
// A CE is part of a bounded metadata chain, never a path or device to open.
func (t *tree) systemUse(ctx context.Context, b []byte) (systemUse, error) {
	var out systemUse
	var alt strings.Builder
	var more, hasNM, wantNM bool
	seen := f.NewWalkGuard(8)
	for {
		var off, n int64
		first := true
		for len(b) > 0 {
			if e := ctx.Err(); e != nil {
				return out, e
			}
			if len(b) == 1 && b[0] == 0 {
				break
			}
			if len(b) < 4 || b[2] < 4 || int(b[2]) > len(b) || b[3] != 1 {
				return out, f.ErrCorrupt
			}
			key := string(b[:2])
			x := b[:b[2]]
			b = b[len(x):]
			switch key {
			case "SP":
				if !first || out.sp || len(x) != 7 || !bytes.Equal(x[4:], []byte{0xbe, 0xef, 0}) {
					return out, f.ErrCorrupt
				}
				out.sp = true
			case "ER":
				if len(x) < 8 || 8+int(x[4])+int(x[5])+int(x[6]) != len(x) {
					return out, f.ErrCorrupt
				}
				label := string(x[8 : 8+int(x[4])])
				if label == "RRIP_1991A" && x[7] == 1 {
					out.er = true
				}
			case "PX":
				if out.kind != 0 || len(x) != 36 && len(x) != 44 {
					return out, f.ErrCorrupt
				}
				for i := 4; i < len(x); i += 8 {
					z, ok := media.Both32(x[i:])
					if !ok {
						return out, f.ErrCorrupt
					}
					if i == 4 {
						out.kind = z & 0170000
					}
				}
			case "NM":
				if len(x) < 6 || x[4]&^byte(1) != 0 || hasNM && !more || alt.Len()+len(x)-5 > 255 {
					return out, f.ErrCorrupt
				}
				alt.Write(x[5:])
				hasNM = true
				more = x[4]&1 != 0
			case "RR":
				if len(x) != 5 {
					return out, f.ErrCorrupt
				}
				wantNM = wantNM || x[4]&8 != 0
			case "SL", "PN", "ZF", "SF":
				out.skip = true
			case "RE", "CL", "PL":
				// Relocated directories require independent validation of both links.
				return out, f.ErrCorrupt
			case "CE":
				if len(x) != 28 || n != 0 {
					return out, f.ErrCorrupt
				}
				sector, a := media.Both32(x[4:])
				shift, c := media.Both32(x[12:])
				length, d := media.Both32(x[20:])
				if !a || !c || !d || length < 4 || shift+length > block || sector*block < t.set.End || sector*block >= t.desc.Size {
					return out, f.ErrCorrupt
				}
				off = sector*block + shift
				n = length
			case "ST":
				if len(x) != 4 {
					return out, f.ErrCorrupt
				}
				b = nil
			case "TF", "PD":
			default:
				return out, f.ErrCorrupt
			}
			first = false
		}
		if n == 0 {
			break
		}
		if e := seen.Visit(uint64(off)); e != nil {
			return out, e
		}
		if len(t.ceClaims) >= 131072 {
			return out, f.ErrBudget
		}
		t.ceClaims = append(t.ceClaims, u.Claim{Member: t.m.ID, Span: f.Span{Offset: off, Length: n}})
		base := off / block * block
		if !t.continuations[base] {
			t.reserve(base, block)
			t.continuations[base] = true
		}
		next, e := t.read(ctx, off, n)
		if e != nil {
			return out, e
		}
		b = next
	}
	if more || wantNM && !hasNM {
		return out, f.ErrCorrupt
	}
	out.alt = alt.String()
	return out, nil
}
