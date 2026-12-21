// Package names decodes on-disk components without using host pathname rules.
// Display, explicit volume comparison rules and directory authorization are separate.
package names

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

type Encoding string

const (
	Bytes   Encoding = "bytes"
	UTF16LE Encoding = "utf16le"
	UTF16BE Encoding = "utf16be"
	// OSTACS0 preserves the leading compression ID per UDF file identifier.
	OSTACS0 Encoding = "osta-cs0"
	// MacRoman leaves the byte at 0xdb unresolved unless a variant is proven.
	MacRoman         Encoding = "mac-roman"
	MacRomanEuro     Encoding = "mac-roman-euro"
	MacRomanCurrency Encoding = "mac-roman-currency"
	// Opaque preserves single-byte components when no mapping is known.
	Opaque Encoding = "opaque"
)

// Original is present when a display path includes a substitute label.
// Components are lower-case hex, separated by '/'. The separators are not
// stored bytes. The full sequence distinguishes a literal label from a hint.
type Original struct {
	Encoding Encoding `json:"encoding"`
	Hex      string   `json:"components_hex"`
}

// Path starts at the root in its zero value. Values are immutable.
type Path struct {
	text        string
	source      Original
	substituted bool
}

func (p Path) String() string { return p.text }
func (p Path) Exact() bool    { return p.text != "" && !p.substituted }
func (p Path) Original() Original {
	if !p.substituted {
		return Original{}
	}
	return p.source
}

// Cost accounts for the two retained strings in a traversal queue.
func (p Path) Cost() int { return len(p.text) + len(p.source.Hex) }

// UTF16 accepts a genuine U+FFFD. A lone surrogate does not decode to U+FFFD.
func UTF16(units []uint16) (string, bool) {
	if len(units) > 255 {
		return "", false
	}
	for i := 0; i < len(units); i++ {
		u := units[i]
		if u < 0xd800 || u > 0xdfff {
			continue
		}
		if u > 0xdbff || i+1 == len(units) || units[i+1] < 0xdc00 || units[i+1] > 0xdfff {
			return "", false
		}
		i++
	}
	return string(utf16.Decode(units)), true
}

// Decode does not apply filesystem-specific separator or attribute rules.
func Decode(raw string, enc Encoding) (string, bool) {
	switch enc {
	case Bytes:
		if len(raw) > 255 || !utf8.ValidString(raw) {
			return "", false
		}
		return raw, true
	case OSTACS0:
		if len(raw) < 2 || len(raw) > 255 {
			return "", false
		}
		switch raw[0] {
		case 8:
			var name strings.Builder
			for i := 1; i < len(raw); i++ {
				name.WriteRune(rune(raw[i]))
			}
			return name.String(), true
		case 16:
			return Decode(raw[1:], UTF16BE)
		}
		return "", false
	case MacRoman, MacRomanEuro, MacRomanCurrency:
		return roman(raw, enc)
	case UTF16LE, UTF16BE:
		if len(raw) > 510 || len(raw)%2 != 0 {
			return "", false
		}
		return UTF16(words(raw, enc))
	}
	return "", false
}
func words(raw string, enc Encoding) []uint16 {
	u := make([]uint16, len(raw)/2)
	for i := range u {
		b := []byte(raw[2*i : 2*i+2])
		if enc == UTF16BE {
			u[i] = binary.BigEndian.Uint16(b)
		} else {
			u[i] = binary.LittleEndian.Uint16(b)
		}
	}
	return u
}

// Child reads one byte-oriented Unix directory entry.
func (p Path) Child(raw string) (Path, bool) { return p.Append(raw, Bytes) }

// Append keeps undecodable names and path-unsafe display characters as
// evidence. Unix and UTF-16 separators are rejected. Some legacy formats
// store a literal slash in one component; escape it as a single label.
// Labels must never participate in a directory grant.
func (p Path) Append(raw string, enc Encoding) (Path, bool) {
	if raw == "" || p.text != "" && p.source.Encoding != enc {
		return Path{}, false
	}
	switch enc {
	case Bytes:
		if len(raw) > 255 || strings.ContainsAny(raw, "/\x00") {
			return Path{}, false
		}
	case OSTACS0:
		// Compression ID 8 stores zero-extended code units, not UTF-8.
		if len(raw) < 2 || len(raw) > 255 {
			return Path{}, false
		}
		switch raw[0] {
		case 8:
			if strings.ContainsAny(raw[1:], "/\x00") {
				return Path{}, false
			}
		case 16:
			if (len(raw)-1)%2 != 0 {
				return Path{}, false
			}
			for _, w := range words(raw[1:], UTF16BE) {
				if w == 0 || w == '/' {
					return Path{}, false
				}
			}
		default:
			return Path{}, false
		}
	case MacRoman, MacRomanEuro, MacRomanCurrency, Opaque:
		if len(raw) > 255 || strings.IndexByte(raw, 0) >= 0 || raw == "." || raw == ".." {
			return Path{}, false
		}
	case UTF16LE, UTF16BE:
		if len(raw) > 510 || len(raw)%2 != 0 {
			return Path{}, false
		}
		for _, w := range words(raw, enc) {
			if w == 0 || w == '/' {
				return Path{}, false
			}
		}
	default:
		return Path{}, false
	}
	value, valid := Decode(raw, enc)
	if value == "." || value == ".." {
		return Path{}, false
	}
	if !valid || strings.ContainsAny(value, "/:\\") || strings.IndexFunc(value, unicode.IsControl) >= 0 {
		sum := sha256.Sum256([]byte(raw))
		value = "~dre-" + hex.EncodeToString(sum[:12])
		p.substituted = true
	}
	if p.text != "" {
		p.text += "/"
		p.source.Hex += "/"
	}
	p.text += value
	p.source.Encoding = enc
	p.source.Hex += hex.EncodeToString([]byte(raw))
	if len(p.text) > 4096 || len(p.source.Hex) > 16384 {
		return Path{}, false
	}
	return p, true
}

// Matches rejects a noncanonical encoding, mixed labels or a forged display.
// A zero value adds no evidence and must be checked by the caller as usual.
func (o Original) Matches(display string) bool {
	if o == (Original{}) {
		return true
	}
	if len(o.Hex) > 16384 || len(display) > 4096 || len(o.Hex) == 0 {
		return false
	}
	var rebuilt strings.Builder
	changed := false
	for part := range strings.SplitSeq(o.Hex, "/") {
		if len(part) > 1020 {
			return false
		}
		b, e := hex.DecodeString(part)
		if e != nil {
			return false
		}
		p, ok := (Path{}).Append(string(b), o.Encoding)
		if !ok || p.source.Hex != part {
			return false
		}
		if rebuilt.Len() != 0 {
			rebuilt.WriteByte('/')
		}
		rebuilt.WriteString(p.String())
		if rebuilt.Len() > len(display) {
			return false
		}
		changed = changed || !p.Exact()
	}
	return changed && rebuilt.String() == display
}
