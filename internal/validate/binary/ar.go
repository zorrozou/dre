package binary

import (
	"bytes"
	"context"
	"fmt"
	"strings"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/validate"
)

const ArMagic = "!<arch>\n"
const arHeader = 60
const arMetadata = 4 << 20

// ar has no explicit final record. A partial next header at the edge
// of the authorized extent cannot certify the preceding end.
func arDecimal(p []byte, base byte) (int64, bool) {
	p = bytes.Trim(p, " ")
	if len(p) == 0 || len(p) > 16 {
		return 0, false
	}
	n := int64(0)
	for _, b := range p {
		if b < '0' || b-'0' >= base {
			return 0, false
		}
		n = n*int64(base) + int64(b-'0')
	}
	return n, true
}

func arName(p []byte) bool {
	if len(p) == 0 {
		return false
	}
	for _, b := range p {
		if b < 32 || b == 127 {
			return false
		}
	}
	return true
}

func arFields(h []byte) (string, int64, bool) {
	if len(h) != arHeader || h[58] != 0x60 || h[59] != '\n' {
		return "", 0, false
	}
	label := bytes.TrimRight(h[:16], " ")
	if !arName(label) {
		return "", 0, false
	}
	size, ok := arDecimal(h[48:58], 10)
	if !ok {
		return "", 0, false
	}
	for i, p := range [][]byte{h[16:28], h[28:34], h[34:40], h[40:48]} {
		p = bytes.Trim(p, " ")
		if len(p) == 0 && label[0] == '/' {
			continue
		}
		if i == 0 && len(p) > 0 && p[0] == '-' {
			p = p[1:]
		}
		base := byte(10)
		if i == 3 {
			base = 8
		}
		if _, ok := arDecimal(p, base); !ok {
			return "", 0, false
		}
	}
	return string(label), size, true
}

func arPossible(h []byte) bool {
	if len(h) == arHeader && h[58] == 0x60 && h[59] == '\n' {
		return true
	}
	if len(h) == 0 || bytes.HasPrefix(h, []byte(ArMagic)) {
		return false
	}
	if len(h) < 16 {
		return arName(h)
	}
	if !arName(bytes.TrimRight(h[:16], " ")) {
		return false
	}
	if len(h) == arHeader {
		_, size := arDecimal(h[48:58], 10)
		return size
	}
	for i, b := range h[16:] {
		if i >= 42 {
			break
		}
		if b != ' ' && b != '-' && (b < '0' || b > '9') {
			return false
		}
	}
	return true
}

// Each valid GNU/SysV long-name offset must start at an entry boundary.
// A name table may contain a final line feed for even record sizing.
func arTable(p []byte) (int64, bool) {
	end := len(p)
	for at := 0; at < end; {
		if at == end-1 && p[at] == '\n' {
			end--
			break
		}
		i := bytes.Index(p[at:], []byte("/\n"))
		if i < 1 || !arName(p[at:at+i]) {
			return 0, false
		}
		at += i + 2
	}
	return int64(end), end > 0
}

func arOffset(p []byte, at int64) bool {
	return at >= 0 && at < int64(len(p)) && (at == 0 || at >= 2 && p[at-2] == '/' && p[at-1] == '\n')
}

// GNU symbol offsets refer to absolute member headers within this
// archive. Limit both metadata bytes and the number of references.
func arSymbols(p []byte, width int) (map[int64]bool, bool) {
	if len(p) < width {
		return nil, false
	}
	word := func(data []byte) uint64 {
		if width == 8 {
			return be.Uint64(data)
		}
		return uint64(be.Uint32(data))
	}
	count := word(p)
	if count > 100000 || count > uint64(len(p)/width-1) {
		return nil, false
	}
	refs := make(map[int64]bool)
	names := p[(int(count)+1)*width:]
	for i := 1; i <= int(count); i++ {
		pos := word(p[i*width:])
		if pos <= 8 || pos >= 1<<63 || pos&1 != 0 {
			return nil, false
		}
		refs[int64(pos)] = true
		n := bytes.IndexByte(names, 0)
		if n < 1 {
			return nil, false
		}
		names = names[n+1:]
	}
	if len(names) > 1 || len(names) == 1 && names[0] != 0 && names[0] != '\n' {
		return nil, false
	}
	return refs, true
}

// PrepareAr records enclosing payload boundaries in ascending marker order.
// Without these boundaries a nested ar might consume its outer sibling.
func PrepareAr(ctx context.Context, v content.View, starts, _ []int64, q c.Request) (validate.Prepared, error) {
	limits := &memberLimits{starts: starts}
	return prepareRecords(ctx, v, starts, q, func(ctx context.Context, v content.View, off int64, q c.Request, _ recordSet) ([]validate.Match, error) {
		return arArchive(ctx, v, off, q, limits)
	})
}

// Ar recognizes regular archives only. Thin references are not opened.
func Ar(ctx context.Context, v content.View, off int64, _ []int64, q c.Request) ([]validate.Match, error) {
	return arArchive(ctx, v, off, q, nil)
}
func arArchive(ctx context.Context, v content.View, off int64, q c.Request, limits *memberLimits) ([]validate.Match, error) {
	s, e := window(ctx, v, off, q, "ar")
	if e != nil {
		return nil, e
	}
	end := limits.end(off, v.Descriptor().Read.End())
	s.limit = min(s.limit, end-off)
	magic, ok, e := s.read(0, 8)
	if e != nil || !ok || string(magic) != ArMagic {
		return nil, e
	}
	var table []byte
	var refs map[int64]bool
	var at int64 = 8
	members := 0
	stop := func(status, reason string) ([]validate.Match, error) {
		prefix := at
		if members == 0 {
			prefix = 0
		}
		return s.interrupted(prefix, 8, status, reason)
	}
	finish := func() ([]validate.Match, error) {
		if members == 0 {
			return stop("unbounded", "no complete ar members")
		}
		if len(refs) != 0 {
			return stop("unbounded", "ar index references an unavailable member")
		}
		return s.result(at, "structured", fmt.Sprintf("%d complete ar members; no explicit archive terminator or payload checksum", members))
	}
	for count := 0; ; count++ {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		if at == s.limit {
			if at < end-s.off {
				return stop("unbounded", "record limit reached before next ar header")
			}
			return finish()
		}
		h, ok, e := s.read(at, min(arHeader, s.limit-at))
		if e != nil {
			return nil, e
		}
		if !ok {
			return stop("unbounded", "missing next ar header")
		}
		name, size, ok := arFields(h)
		if !ok {
			if !arPossible(h) {
				return finish()
			}
			if len(h) < arHeader {
				return stop("unbounded", "truncated ar member header")
			}
			return stop("failed", "malformed ar member header")
		}
		if count >= 100000 {
			return stop("unbounded", "ar member count limit")
		}
		payload := at + arHeader
		span := size + size%2
		if span > s.limit-payload {
			return stop("unbounded", "ar member exceeds available record")
		}
		if size%2 != 0 {
			b, ok, e := s.read(payload+size, 1)
			if e != nil {
				return nil, e
			}
			if !ok {
				return stop("unbounded", "missing ar alignment byte")
			}
			if b[0] != '\n' {
				return stop("failed", "invalid ar alignment byte")
			}
		}
		switch name {
		case "/", "/SYM64/", "//":
			if size > arMetadata {
				return stop("unbounded", "ar metadata limit reached")
			}
			if size == 0 || members > 0 {
				return stop("failed", "empty or misplaced ar table")
			}
			b, ok, e := s.read(payload, size)
			if e != nil {
				return nil, e
			}
			if !ok {
				return stop("unbounded", "incomplete ar table")
			}
			if name == "//" {
				n, valid := arTable(b)
				if !valid || table != nil {
					return stop("failed", "invalid ar long-name table")
				}
				table = b[:n]
			} else {
				if count != 0 {
					return stop("unbounded", "unsupported secondary ar index")
				}
				width := 4
				if name == "/SYM64/" {
					width = 8
				}
				refs, ok = arSymbols(b, width)
				if !ok {
					return stop("failed", "invalid ar symbol directory")
				}
			}
		default:
			body := payload
			switch {
			case strings.HasPrefix(name, "#1/"):
				n, ok := arDecimal([]byte(name[3:]), 10)
				if !ok || n <= 0 || n > size || n > 4096 {
					return stop("failed", "invalid BSD ar name length")
				}
				b, ok, e := s.read(payload, n)
				if e != nil {
					return nil, e
				}
				if !ok {
					return stop("unbounded", "missing BSD ar name")
				}
				body += n
				if !arName(bytes.TrimRight(b, "\x00")) {
					return stop("failed", "invalid BSD ar name")
				}
			case name[0] == '/':
				n, ok := arDecimal([]byte(name[1:]), 10)
				if !ok || !arOffset(table, n) {
					return stop("failed", "ar long name does not start at a table entry")
				}
			}
			limits.include(off+body, off+payload+size)
			delete(refs, at)
			members++
		}
		at = payload + span
	}
}
