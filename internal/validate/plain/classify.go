// Package plain classifies bounded text fragments. A syntax score is not
// a probability and cannot establish file boundaries or a source path.
package plain

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"
)

const MaxBlock = 65536

// Result contains only public vocabulary and counts. No snippets, values,
// filenames or other input strings are returned to the report layer.
type Result struct {
	ID, Kind             string
	Score, Signals       int
	Used, Padding, Split int
}

// Permit a character interrupted at a block edge, but not invalid data
// in the middle. Retain the original bytes in the reported extent.
func readable(raw []byte) ([]byte, bool) {
	p := raw
	for len(p) > 0 && len(raw)-len(p) < 3 && p[0]&0xc0 == 0x80 {
		p = p[1:]
	}
	if len(p) < 24 {
		return nil, false
	}
	visible, letters, spaces := 0, 0, 0
	var frequency [128]int
	peak, nonASCII := 0, 0
	var distinct [4]rune
	count := 0
	for i := 0; i < len(p); {
		r, width := utf8.DecodeRune(p[i:])
		if r == utf8.RuneError && width == 1 {
			if utf8.FullRune(p[i:]) {
				return nil, false
			}
			p = p[:i]
			break
		}
		i += width
		if r < 128 {
			frequency[r]++
			peak = max(peak, frequency[r])
		} else {
			nonASCII++
		}
		switch r {
		case '\t', '\n', '\r', '\f', ' ':
			spaces++
			continue
		}
		if !unicode.IsPrint(r) {
			return nil, false
		}
		visible++
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			letters++
		}
		if count < len(distinct) {
			seen := false
			for _, old := range distinct[:count] {
				if old == r {
					seen = true
					break
				}
			}
			if !seen {
				distinct[count] = r
				count++
			}
		}
	}
	// Uniform random printable data often happens to contain punctuation
	// and short keywords. Treat large, flat ASCII distributions as weak.
	if len(p) >= 1024 && nonASCII == 0 && peak*50 < len(p) {
		return nil, false
	}
	return p, visible >= 16 && letters >= 8 && count == len(distinct) && (spaces > 0 || letters >= 16)
}

func hits(s string, patterns []string) int {
	n := 0
	for _, token := range patterns {
		if strings.Contains(s, token) {
			n++
		}
	}
	return n
}

// Do not treat a colon in a brace-delimited language as proof of JSON.
// Accept sequences of objects or arrays from adjacent lines as well.
func objects(p []byte) bool {
	if len(p) == 0 || p[0] != '{' && p[0] != '[' {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(p))
	var item json.RawMessage
	for count := 0; ; count++ {
		err := d.Decode(&item)
		if err == io.EOF {
			return count > 0
		}
		if err != nil || len(item) == 0 || item[0] != '{' && item[0] != '[' {
			return false
		}
	}
}

func columns(p []byte) bool {
	if bytes.Count(p, []byte{','}) < 3 || bytes.Count(p, []byte{'\n'}) < 2 {
		return false
	}
	r := csv.NewReader(bytes.NewReader(p))
	r.ReuseRecord = true
	for n := 0; ; n++ {
		row, err := r.Read()
		if err == io.EOF {
			return n >= 3
		}
		if err != nil || len(row) < 2 || len(row) > 256 {
			return false
		}
		if n == 0 && len(row) == 2 {
			for _, value := range row {
				if strings.ContainsAny(value, " .!?") {
					return false
				}
			}
		}
	}
}

func assignments(p []byte) bool {
	n := 0
	for line := range bytes.Lines(p) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 || line[0] == '#' {
			continue
		}
		left, _, ok := bytes.Cut(bytes.TrimPrefix(line, []byte("export ")), []byte{'='})
		if !ok || len(left) == 0 || len(left) > 128 {
			return false
		}
		for i, c := range left {
			if c == '_' || c >= 'A' && c <= 'Z' || i > 0 && c >= '0' && c <= '9' {
				continue
			}
			return false
		}
		n++
	}
	return n >= 3
}

// A bracket is not sufficient: require an assignment with a key and
// actual configuration lines. Prefer INI if there is no specific TOML cue.
func settings(p []byte) (index int, ok bool) {
	sections, entries, specific, other := 0, 0, 0, 0
	for line := range bytes.Lines(p) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 || line[0] == '#' || line[0] == ';' {
			continue
		}
		if len(line) >= 3 && line[0] == '[' && line[len(line)-1] == ']' {
			name := line[1 : len(line)-1]
			if len(name) >= 3 && name[0] == '[' && name[len(name)-1] == ']' {
				name = name[1 : len(name)-1]
				specific++
			}
			if !keyName(name) {
				other++
				continue
			}
			if bytes.IndexByte(name, '.') >= 0 {
				specific++
			}
			sections++
			continue
		}
		left, right, found := bytes.Cut(line, []byte{'='})
		if !found || !keyName(bytes.TrimSpace(left)) {
			other++
			continue
		}
		entries++
		value := bytes.TrimSpace(right)
		if len(value) >= 2 && (value[0] == '"' && value[len(value)-1] == '"' ||
			value[0] == '[' && value[len(value)-1] == ']') {
			specific++
		}
	}
	if entries == 0 || other > entries/2 {
		return 0, false
	}
	if specific >= 1 && sections != 0 || specific >= 2 {
		return 21, true
	}
	if sections > 0 {
		return 22, true
	}
	return 0, false
}

func keyName(p []byte) bool {
	if len(p) == 0 || len(p) > 128 {
		return false
	}
	for _, v := range p {
		if !(v >= 'A' && v <= 'Z' || v >= 'a' && v <= 'z' || v >= '0' && v <= '9' || v == '_' || v == '-' || v == '.') {
			return false
		}
	}
	return true
}

// Inspect works on a single input block. No decoding or execution of
// untrusted programs is performed. Padding stays part of the source.
func Inspect(b []byte) Result {
	if len(b) < 24 || len(b) > MaxBlock {
		return Result{}
	}
	raw := bytes.TrimRight(b, "\x00")
	if len(raw) < 24 || bytes.IndexByte(raw, 0) >= 0 {
		return Result{}
	}
	p, ok := readable(raw)
	if !ok {
		return Result{}
	}
	split := len(raw) - len(p)
	p = bytes.TrimSpace(p)
	base := Result{Kind: "plain", Score: 40, Used: len(raw), Padding: len(b) - len(raw), Split: split}
	tagged := func(index, score, n int) Result {
		r := base
		r.Kind = profiles[index].name
		r.ID = profiles[index].id
		r.Score = score
		r.Signals = n
		return r
	}
	if objects(p) {
		return tagged(18, 98, 1)
	}
	if bytes.IndexByte(p, '=') >= 0 {
		if assignments(p) {
			return tagged(23, 90, 1)
		}
		if index, ok := settings(p); ok {
			return tagged(index, 89, 2)
		}
	}
	if columns(p) {
		return tagged(24, 90, 1)
	}
	s := "\n" + strings.ToLower(string(p)) + "\n"
	high, next := 0, 0
	best := base
	for i, l := range profiles {
		if len(l.anchors) == 0 {
			continue
		}
		strong := hits(s, l.anchors)
		if strong == 0 {
			continue
		}
		supporting := hits(s, l.context)
		if supporting == 0 || strong+supporting < 3 {
			continue
		}
		weight := strong*12 + supporting*5
		if weight > high {
			next, high = high, weight
			best = tagged(i, min(96, 50+weight), strong+supporting)
		} else if weight > next {
			next = weight
		}
	}
	if high-next < 3 {
		return base
	}
	return best
}
