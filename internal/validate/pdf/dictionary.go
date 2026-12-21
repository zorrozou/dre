package pdf

import (
	"bytes"
	"math"
)

// Bounded syntax for direct metadata objects. Strings and hex strings
// remain opaque so that keys in a comment, ID or string cannot override a
// cross-reference field. No page content or actions are interpreted.
type lexer struct {
	b        []byte
	p, nodes int
}

func white(b byte) bool { return b == 0 || b == 9 || b == 10 || b == 12 || b == 13 || b == 32 }
func delim(b byte) bool { return white(b) || bytes.IndexByte([]byte("()<>[]{}/%"), b) >= 0 }
func (l *lexer) spaces() {
	for l.p < len(l.b) && white(l.b[l.p]) {
		l.p++
	}
}
func (l *lexer) skip() {
	for {
		l.spaces()
		if l.p == len(l.b) || l.b[l.p] != '%' {
			return
		}
		for l.p < len(l.b) && l.b[l.p] != '\r' && l.b[l.p] != '\n' {
			l.p++
		}
	}
}
func (l *lexer) word(s string) bool {
	l.skip()
	end := l.p + len(s)
	if end > len(l.b) || string(l.b[l.p:end]) != s || end < len(l.b) && !delim(l.b[end]) {
		return false
	}
	l.p = end
	return true
}
func (l *lexer) number() int64 {
	l.skip()
	start := l.p
	var x int64
	for l.p < len(l.b) && l.b[l.p] >= '0' && l.b[l.p] <= '9' {
		d := int64(l.b[l.p] - '0')
		if x > (math.MaxInt64-d)/10 {
			return -1
		}
		x = x*10 + d
		l.p++
	}
	if l.p == start || l.p < len(l.b) && !delim(l.b[l.p]) {
		return -1
	}
	return x
}
func (l *lexer) eol() bool {
	if l.p == len(l.b) {
		return false
	}
	switch l.b[l.p] {
	case '\n':
		l.p++
	case '\r':
		l.p++
		if l.p < len(l.b) && l.b[l.p] == '\n' {
			l.p++
		}
	default:
		return false
	}
	return true
}
func (l *lexer) key() string {
	l.skip()
	if l.p == len(l.b) || l.b[l.p] != '/' {
		return ""
	}
	start := l.p
	l.p++
	for l.p < len(l.b) && !delim(l.b[l.p]) {
		if l.p-start > 256 || l.b[l.p] == '#' {
			return ""
		}
		l.p++
	}
	if l.p == start+1 {
		return ""
	}
	return string(l.b[start:l.p])
}

type value struct {
	kind string
	n, g int64
	dict dictionary
	list []value
}
type dictionary map[string]value

func (d dictionary) number(k string, absent int64) int64 {
	v, ok := d[k]
	if !ok {
		return absent
	}
	if v.kind != "int" {
		return -1
	}
	return v.n
}

func (l *lexer) parse(depth int) value {
	l.nodes++
	l.skip()
	if depth > 24 || l.nodes > 32768 || l.p == len(l.b) {
		return value{}
	}
	switch l.b[l.p] {
	case '/':
		return value{kind: l.key()}
	case '<':
		if bytes.HasPrefix(l.b[l.p:], []byte("<<")) {
			l.p += 2
			d := dictionary{}
			for {
				l.skip()
				if bytes.HasPrefix(l.b[l.p:], []byte(">>")) {
					l.p += 2
					return value{kind: "dict", dict: d}
				}
				name := l.key()
				if name == "" || d[name].kind != "" {
					return value{}
				}
				v := l.parse(depth + 1)
				if v.kind == "" {
					return value{}
				}
				d[name] = v
			}
		}
		l.p++
		for l.p < len(l.b) {
			b := l.b[l.p]
			l.p++
			if b == '>' {
				return value{kind: "hex"}
			}
			if !white(b) && !(b >= 'a' && b <= 'f' || b >= 'A' && b <= 'F' || b >= '0' && b <= '9') {
				break
			}
		}
	case '[':
		l.p++
		var a []value
		for {
			l.skip()
			if l.p == len(l.b) {
				return value{}
			}
			if l.b[l.p] == ']' {
				l.p++
				return value{kind: "list", list: a}
			}
			v := l.parse(depth + 1)
			if v.kind == "" {
				return value{}
			}
			a = append(a, v)
		}
	case '(':
		l.p++
		level := 1
		for l.p < len(l.b) {
			b := l.b[l.p]
			l.p++
			switch b {
			case '\\':
				if l.p < len(l.b) {
					l.p++
				}
			case '(':
				level++
			case ')':
				level--
				if level == 0 {
					return value{kind: "string"}
				}
			}
		}
	default:
		if n := l.number(); n >= 0 {
			after := l.p
			g := l.number()
			if g >= 0 && l.word("R") {
				if n == 0 || g > 65535 {
					return value{}
				}
				return value{kind: "ref", n: n, g: g}
			}
			l.p = after
			return value{kind: "int", n: n}
		}
		if l.word("true") || l.word("false") || l.word("null") {
			return value{kind: "literal"}
		}
	}
	return value{}
}
