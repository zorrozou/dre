package binary

import (
	"context"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
)

// The first four bytes also identify one variant of universal Mach-O.
// A supported class version cannot be a supported Mach-O slice count.
const ClassMagic = "\xca\xfe\xba\xbe"

func ClassHeader(b []byte) bool {
	if len(b) < 10 || string(b[:4]) != ClassMagic {
		return false
	}
	minor, major := be.Uint16(b[4:]), be.Uint16(b[6:])
	return major >= 45 && major <= 70 && (major < 56 || minor == 0 || minor == 65535) && be.Uint16(b[8:]) >= 3
}

// tableCursor reads small fields without a request per byte. Only the
// field being consumed needs to be readable. A missing byte in the next
// record, or inside an opaque payload, is not a metadata error.
type tableCursor struct {
	scope
	pos               int64
	start, noPrefetch int64
	buf               []byte
	err               error
	missing, invalid  bool
}

func (r *tableCursor) good() bool { return r.err == nil && !r.invalid && !r.missing }

func (r *tableCursor) skip(n int64) {
	if !r.good() {
		return
	}
	if n < 0 || n > r.limit-r.pos {
		r.missing = true
		return
	}
	r.pos += n
}
func (r *tableCursor) take(n int64) []byte {
	if !r.good() {
		return nil
	}
	if n < 0 || n > r.limit-r.pos {
		r.missing = true
		return nil
	}
	if n == 0 {
		return nil
	}
	p := r.pos - r.start
	if p < 0 || p+n > int64(len(r.buf)) {
		size := n
		if r.pos >= r.noPrefetch {
			size = min(r.limit-r.pos, max(n, 4096))
		}
		b, ok, e := r.read(r.pos, size)
		if e == nil && !ok && size > n {
			r.noPrefetch = r.pos + size
			b, ok, e = r.read(r.pos, n)
		}
		if e != nil || !ok {
			r.err = e
			r.missing = !ok
			return nil
		}
		r.buf = b
		r.start = r.pos
		p = 0
	}
	r.pos += n
	return r.buf[p : p+n]
}
func (r *tableCursor) u1() byte {
	if b := r.take(1); b != nil {
		return b[0]
	}
	return 0
}
func (r *tableCursor) u2() uint16 {
	if b := r.take(2); b != nil {
		return be.Uint16(b)
	}
	return 0
}
func (r *tableCursor) u4() uint32 {
	if b := r.take(4); b != nil {
		return be.Uint32(b)
	}
	return 0
}

// JVMS 4.4.7 uses two bytes for U+0000 and encodes UTF-16 code units,
// including surrogate pairs, separately. A plain UTF-8 decoder would
// reject valid constants and admit invalid four-byte encodings.
func classUTF(b []byte) bool {
	for i := 0; i < len(b); {
		v := b[i]
		i++
		switch {
		case v >= 1 && v < 128:
		case v == 0xc0:
			if i == len(b) || b[i] != 0x80 {
				return false
			}
			i++
		case v >= 0xc2 && v < 0xe0:
			if i == len(b) || b[i]&0xc0 != 0x80 {
				return false
			}
			i++
		case v >= 0xe0 && v < 0xf0:
			if len(b)-i < 2 || b[i]&0xc0 != 0x80 || b[i+1]&0xc0 != 0x80 || v == 0xe0 && b[i] < 0xa0 {
				return false
			}
			i += 2
		default:
			return false
		}
	}
	return true
}

type classEntry struct {
	tag  byte
	a, b uint16
	name string
}
type classReader struct {
	tableCursor
	major, minor       uint16
	pool               []classEntry
	records            int
	bootstrap, needed  int
	module, moduleRefs bool
}

func (r *classReader) entry(i uint16) classEntry {
	if i == 0 || int(i) >= len(r.pool) || r.pool[i].tag == 0 {
		r.invalid = true
		return classEntry{}
	}
	return r.pool[i]
}
func (r *classReader) expect(i uint16, tag byte) classEntry {
	x := r.entry(i)
	if x.tag != tag {
		r.invalid = true
	}
	return x
}

func (r *classReader) constants(n uint16) {
	r.pool = make([]classEntry, n)
	for i := 1; i < len(r.pool) && r.good(); i++ {
		x := &r.pool[i]
		x.tag = r.u1()
		switch x.tag {
		case 1:
			size := r.u2()
			p := r.take(int64(size))
			if !classUTF(p) {
				r.invalid = true
				return
			}
			x.a = size
			// Keep only fixed labels needed for structural checks, never class data.
			switch string(p) {
			case "java/lang/Object", "module-info", "Module", "Code", "SourceFile", "ConstantValue", "BootstrapMethods", "Synthetic", "Deprecated":
				x.name = string(p)
			}
		case 3, 4:
			r.skip(4)
		case 5, 6:
			r.skip(8)
			i++
			if i >= len(r.pool) {
				r.invalid = true
			}
		case 7, 8, 16, 19, 20:
			x.a = r.u2()
		case 9, 10, 11, 12, 17, 18:
			x.a = r.u2()
			x.b = r.u2()
		case 15:
			x.a = uint16(r.u1())
			x.b = r.u2()
		default:
			r.invalid = true
		}
		if r.pos > 64<<20 {
			r.missing = true
		}
	}
	for _, x := range r.pool {
		if !r.good() {
			return
		}
		switch x.tag {
		case 7, 8, 16, 19, 20:
			if x.tag >= 19 {
				r.moduleRefs = true
			}
			if x.tag == 16 && r.major < 51 || x.tag >= 19 && r.major < 53 {
				r.invalid = true
			}
			if r.expect(x.a, 1).a == 0 && x.tag != 8 {
				r.invalid = true
			}
		case 9, 10, 11:
			r.expect(x.a, 7)
			r.expect(x.b, 12)
		case 12:
			if r.expect(x.a, 1).a == 0 || r.expect(x.b, 1).a == 0 {
				r.invalid = true
			}
		case 15:
			if r.major < 51 {
				r.invalid = true
			}
			dest := r.entry(x.b).tag
			switch x.a {
			case 1, 2, 3, 4:
				if dest != 9 {
					r.invalid = true
				}
			case 5, 8:
				if dest != 10 {
					r.invalid = true
				}
			case 6, 7:
				if dest != 10 && (r.major < 52 || dest != 11) {
					r.invalid = true
				}
			case 9:
				if dest != 11 {
					r.invalid = true
				}
			default:
				r.invalid = true
			}
		case 17, 18:
			if r.major < 51 || x.tag == 17 && r.major < 55 {
				r.invalid = true
			}
			r.needed = max(r.needed, 1+int(x.a))
			r.expect(x.b, 12)
		}
	}
}

type classLevel uint8

const (
	classTop classLevel = iota
	classField
	classMethod
	classCode
)

func (r *classReader) code() {
	r.skip(4) // max_stack, max_locals
	size := int64(r.u4())
	if size == 0 || size > 65535 || size > r.limit-r.pos {
		r.invalid = true
		return
	}
	r.skip(size)
	for n := r.u2(); n > 0 && r.good(); n-- {
		start, end, target, kind := r.u2(), r.u2(), r.u2(), r.u2()
		if start >= end || int64(end) > size || int64(target) >= size {
			r.invalid = true
			return
		}
		if kind != 0 {
			r.expect(kind, 7)
		}
	}
	r.attributes(classCode)
}

func (r *classReader) attributes(level classLevel) bool {
	code, boots, mod, source, value := false, false, false, false, false
	for n := r.u2(); n > 0 && r.good(); n-- {
		r.records++
		if r.records > 1<<20 {
			r.missing = true
			break
		}
		ref := r.expect(r.u2(), 1)
		length := int64(r.u4())
		if !r.good() {
			break
		}
		if ref.a == 0 {
			r.invalid = true
			break
		}
		if length > r.limit-r.pos {
			r.missing = true
			break
		}
		end, outer := r.pos+length, r.limit
		r.limit = end
		switch ref.name {
		case "Code":
			if level != classMethod || code {
				r.invalid = true
				return false
			}
			code = true
			r.code()
		case "SourceFile":
			if level != classTop || source || length != 2 {
				r.invalid = true
				return false
			}
			source = true
			r.expect(r.u2(), 1)
		case "Synthetic", "Deprecated":
			if length != 0 {
				r.invalid = true
			}
		case "ConstantValue":
			if level != classField || value || length != 2 {
				r.invalid = true
				return false
			}
			value = true
			switch r.entry(r.u2()).tag {
			case 3, 4, 5, 6, 8:
			default:
				r.invalid = true
			}
		case "BootstrapMethods":
			if level != classTop || boots || r.major < 51 {
				r.invalid = true
				return false
			}
			boots = true
			r.bootstrap = int(r.u2())
			for i := 0; i < r.bootstrap && r.good(); i++ {
				r.expect(r.u2(), 15)
				for count := r.u2(); count > 0 && r.good(); count-- {
					switch r.entry(r.u2()).tag {
					case 3, 4, 5, 6, 7, 8, 15, 16, 17:
					default:
						r.invalid = true
					}
				}
			}
		case "Module":
			if level != classTop || !r.module || mod || length < 16 {
				r.invalid = true
				return false
			}
			mod = true
			r.moduleTable()
		default:
			r.skip(length)
		}
		r.limit = outer
		if r.pos != end {
			r.invalid = true
		}
	}
	if level == classTop && (r.module != mod || r.bootstrap < r.needed) {
		r.invalid = true
	}
	return code
}

func (r *classReader) moduleTable() {
	version := func() {
		if i := r.u2(); i != 0 {
			r.expect(i, 1)
		}
	}
	r.expect(r.u2(), 19)
	flags := r.u2()
	version()
	for n := r.u2(); n > 0 && r.good(); n-- { // requires
		r.expect(r.u2(), 19)
		r.skip(2)
		version()
	}
	for section := 0; section < 2; section++ { // exports and opens
		n := r.u2()
		if section == 1 && flags&0x20 != 0 && n != 0 {
			r.invalid = true
			return
		}
		for ; n > 0 && r.good(); n-- {
			r.expect(r.u2(), 20)
			r.skip(2)
			for m := r.u2(); m > 0 && r.good(); m-- {
				r.expect(r.u2(), 19)
			}
		}
	}
	for n := r.u2(); n > 0 && r.good(); n-- {
		r.expect(r.u2(), 7)
	} // uses
	for n := r.u2(); n > 0 && r.good(); n-- { // provides
		r.expect(r.u2(), 7)
		m := r.u2()
		if m == 0 {
			r.invalid = true
			return
		}
		for ; m > 0 && r.good(); m-- {
			r.expect(r.u2(), 7)
		}
	}
}

func (r *classReader) definition() {
	access, self, super := r.u2(), r.u2(), r.u2()
	r.module = access&0x8000 != 0
	ref := r.expect(self, 7)
	label := r.expect(ref.a, 1).name
	if r.module {
		if access != 0x8000 || r.major < 53 || label != "module-info" || super != 0 {
			r.invalid = true
		}
	} else if r.moduleRefs || self == super || (super == 0) != (label == "java/lang/Object") {
		r.invalid = true
	}
	if super != 0 {
		r.expect(super, 7)
	}
	interfaces := r.u2()
	if r.module && interfaces != 0 {
		r.invalid = true
	}
	for ; interfaces > 0 && r.good(); interfaces-- {
		r.expect(r.u2(), 7)
	}
	for _, level := range []classLevel{classField, classMethod} {
		count := r.u2()
		if r.module && count != 0 {
			r.invalid = true
		}
		for ; count > 0 && r.good(); count-- {
			flags := r.u2()
			if r.expect(r.u2(), 1).a == 0 || r.expect(r.u2(), 1).a == 0 {
				r.invalid = true
				return
			}
			found := r.attributes(level)
			if level == classMethod && found != (flags&0x500 == 0) {
				r.invalid = true
			}
		}
	}
	r.attributes(classTop)
}

// JavaClass follows the class, member and attribute tables in JVMS 4.
// This is a boundary check. Do not load classes, invoke methods, or infer
// a delivery path from a class name.
// https://docs.oracle.com/javase/specs/jvms/se26/html/jvms-4.html
func JavaClass(ctx context.Context, v content.View, off int64, _ []int64, q c.Request) ([]validate.Match, error) {
	s, e := window(ctx, v, off, q, "class")
	if e != nil {
		return nil, e
	}
	b, ok, e := s.read(0, 10)
	if e != nil || !ok || !ClassHeader(b) {
		return nil, e
	}
	r := classReader{tableCursor: tableCursor{scope: s, pos: 10}, major: be.Uint16(b[6:]), minor: be.Uint16(b[4:])}
	if r.major == 45 && r.minor < 3 {
		return s.result(10, "unbounded", "unsupported early class attribute layout")
	}
	count := be.Uint16(b[8:])
	// Every occupied entry needs at least three bytes. Even two-slot
	// constants need nine. Bound the allocation on a short input.
	if int64(count-1)*3+14 > s.limit-10 {
		return s.short(10)
	}
	r.constants(count)
	if r.good() {
		r.definition()
	}
	if r.err != nil {
		return nil, r.err
	}
	if r.missing {
		return s.result(10, "unbounded", "class metadata missing or beyond the input or table limit")
	}
	if r.invalid {
		return s.result(10, "failed", "inconsistent class constants, references, members or attributes")
	}
	return s.result(r.pos, "structured", "class version, pool references and member tables establish the end, bytecode not executed or verified")
}
