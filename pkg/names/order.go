package names

import (
	"encoding/binary"
	"slices"
	"strings"
)

const (
	// Ignore skips a unit only when required by the filesystem's comparison
	// table. Zero is an ordinary weight and has no special meaning.
	Ignore uint32 = 65536
	// Unmapped prevents a partial table from claiming a reliable comparison.
	Unmapped uint32 = 65537
)

// Order forms comparison keys over raw unsigned bytes or UTF-16 units.
// Its zero value has no comparison rules. A table belongs to one verified
// directory or volume version, never to the host locale.
type Order struct {
	enc     Encoding
	weights []uint32
	binary  bool
}

func width(enc Encoding) int {
	switch enc {
	case Bytes, MacRoman, MacRomanEuro, MacRomanCurrency, Opaque:
		return 1
	case UTF16LE, UTF16BE:
		return 2
	}
	return 0
}

// NewOrder copies the complete weight table, including any explicitly
// unknown entries. Weights are in [0,65535] or Ignore or Unmapped.
func NewOrder(enc Encoding, weights []uint32) (Order, bool) {
	size := width(enc)
	if size == 0 || len(weights) != 1<<(size*8) {
		return Order{}, false
	}
	for _, w := range weights {
		if w > Unmapped {
			return Order{}, false
		}
	}
	return Order{enc: enc, weights: slices.Clone(weights)}, true
}

// BinaryOrder is for format-defined unsigned code-unit ordering. It must
// never be used as a fallback for a missing or damaged comparison table.
func BinaryOrder(enc Encoding) (Order, bool) {
	if width(enc) == 0 {
		return Order{}, false
	}
	return Order{enc: enc, binary: true}, true
}

// Key returns an opaque bytewise-sortable value scoped to this table.
// Empty catalog keys are allowed. Structural and display validity must
// be checked separately. Equal keys do not imply an identical raw path.
func (o Order) Key(raw string) (string, bool) {
	n := width(o.enc)
	if n == 0 || len(raw) > 255*n || len(raw)%n != 0 {
		return "", false
	}
	if o.binary && o.enc != UTF16LE {
		return raw, true
	}
	b := make([]byte, 0, len(raw)/n*2)
	for i := 0; i < len(raw); i += n {
		x := uint16(raw[i])
		if o.enc == UTF16LE {
			x |= uint16(raw[i+1]) << 8
		}
		if o.enc == UTF16BE {
			x = x<<8 | uint16(raw[i+1])
		}
		if !o.binary {
			w := o.weights[x]
			if w == Unmapped {
				return "", false
			}
			if w == Ignore {
				continue
			}
			x = uint16(w)
		}
		b = binary.BigEndian.AppendUint16(b, x)
	}
	return string(b), true
}

// Compare compares only fully known keys, even when their first units
// differ. An unknown suffix cannot safely participate in a sorted index.
func (o Order) Compare(a, b string) (int, bool) {
	ka, ok := o.Key(a)
	if !ok {
		return 0, false
	}
	kb, ok := o.Key(b)
	if !ok {
		return 0, false
	}
	return strings.Compare(ka, kb), true
}
