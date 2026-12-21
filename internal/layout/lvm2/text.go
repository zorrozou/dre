// Package lvm2 reads LVM text metadata from authorized, static byte views.
// It does not invoke device-mapper, resolve path hints or activate volumes.
package lvm2

import (
	"bytes"
	"errors"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

const maxText = 4 << 20
const maxTokens = 65536

var errFormat = errors.New("invalid LVM2 text grammar")
var errValue = errors.New("invalid LVM2 metadata field")

// A small bounded parser for the metadata subset of the LVM configuration
// grammar. It never resolves includes, evaluates expressions, or follows
// device names. Unknown attributes are parsed and discarded after decoding.
type tree map[string]value
type atom struct {
	text   string
	quoted bool
}
type value struct {
	block  tree
	list   []atom
	scalar atom
}
type decoder struct {
	b          []byte
	pos, items int
}

func isNameChar(ch byte) bool {
	return ch >= '0' && ch <= '9' || ch >= 'A' && ch <= 'Z' || ch >= 'a' && ch <= 'z' || ch == '.' || ch == '_' || ch == '+' || ch == '-'
}
func validName(s string) bool {
	if len(s) == 0 || len(s) > 127 || s[0] == '-' || s == "." || s == ".." {
		return false
	}
	for i := range s {
		if !isNameChar(s[i]) {
			return false
		}
	}
	return true
}
func (d *decoder) peek() byte {
	for d.pos < len(d.b) {
		x := d.b[d.pos]
		switch x {
		case ' ', '\r', '\n', '\t':
			d.pos++
		case '#':
			for d.pos < len(d.b) && d.b[d.pos] != '\n' {
				d.pos++
			}
		default:
			return x
		}
	}
	return 0
}
func (d *decoder) take(ch byte) bool {
	if d.peek() != ch {
		return false
	}
	d.pos++
	return true
}
func (d *decoder) word() string {
	start := d.pos
	for d.pos < len(d.b) && isNameChar(d.b[d.pos]) {
		d.pos++
	}
	return string(d.b[start:d.pos])
}

func (d *decoder) scalar() (atom, error) {
	d.items++
	if d.items > maxTokens {
		return atom{}, errFormat
	}
	if d.take('"') {
		var s strings.Builder
		for d.pos < len(d.b) {
			ch := d.b[d.pos]
			d.pos++
			if ch == '"' {
				return atom{text: s.String(), quoted: true}, nil
			}
			if ch == '\\' {
				if d.pos >= len(d.b) {
					return atom{}, errFormat
				}
				ch = d.b[d.pos]
				d.pos++
				if ch != '"' && ch != '\\' {
					return atom{}, errFormat
				}
			}
			if ch < 32 || s.Len() >= 65536 {
				return atom{}, errFormat
			}
			s.WriteByte(ch)
		}
		return atom{}, errFormat
	}
	s := d.word()
	if len(s) == 0 || len(s) > 64 {
		return atom{}, errFormat
	}
	return atom{text: s}, nil
}

func (d *decoder) block(depth int) (tree, error) {
	if depth > 24 {
		return nil, errFormat
	}
	node := make(tree)
	for {
		ch := d.peek()
		if depth == 0 && ch == 0 || depth > 0 && d.take('}') {
			return node, nil
		}
		key := d.word()
		d.items++
		if !validName(key) || d.items > maxTokens {
			return nil, errFormat
		}
		if _, exists := node[key]; exists {
			return nil, errFormat
		}
		var v value
		var err error
		switch {
		case d.take('{'):
			v.block, err = d.block(depth + 1)
		case d.take('='):
			if d.take('[') {
				v.list = make([]atom, 0)
				for !d.take(']') {
					s, e := d.scalar()
					if e != nil {
						return nil, e
					}
					v.list = append(v.list, s)
					if d.peek() != ']' && !d.take(',') {
						return nil, errFormat
					}
				}
			} else {
				v.scalar, err = d.scalar()
			}
		default:
			return nil, errFormat
		}
		if err != nil {
			return nil, err
		}
		node[key] = v
	}
}

func parseText(b []byte) (tree, error) {
	if len(b) == 0 || len(b) > maxText {
		return nil, errFormat
	}
	b = bytes.TrimRight(b, "\x00")
	if len(b) == 0 || bytes.IndexByte(b, 0) >= 0 || !utf8.Valid(b) {
		return nil, errFormat
	}
	d := decoder{b: b}
	return d.block(0)
}

func (t tree) children() []string {
	var names []string
	for name, v := range t {
		if v.block != nil {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}
func (t tree) str(key string) string {
	v := t[key].scalar
	if !v.quoted {
		return ""
	}
	return v.text
}
func (t tree) has(key, s string) bool {
	for _, v := range t[key].list {
		if v.quoted && v.text == s {
			return true
		}
	}
	return false
}
func (a atom) number() (int64, error) {
	if a.quoted || len(a.text) == 0 {
		return 0, errValue
	}
	n, e := strconv.ParseUint(a.text, 10, 63)
	if e != nil {
		return 0, errValue
	}
	return int64(n), nil
}
func (t tree) num(key string) (int64, error) { return t[key].scalar.number() }
func (t tree) optional(key string) (int64, error) {
	if _, ok := t[key]; !ok {
		return 0, nil
	}
	return t.num(key)
}
