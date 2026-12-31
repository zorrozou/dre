package xlsx

import (
	"bytes"
	"context"
	"encoding/xml"
	"io"
	"strconv"
	"strings"
)

func attr(t xml.StartElement, ns, key string) string {
	for _, a := range t.Attr {
		if a.Name.Space == ns && a.Name.Local == key {
			return a.Value
		}
	}
	return ""
}
func plain(t xml.StartElement, key string) string { return attr(t, "", key) }

func natural(s string, max int) (int, bool) {
	if s == "" || len(s) > 10 || len(s) > 1 && s[0] == '0' || s[0] < '0' || s[0] > '9' {
		return 0, false
	}
	n, e := strconv.ParseUint(s, 10, 31)
	return int(n), e == nil && n <= uint64(max)
}

// Only the simple UTF-8 XML profile used by this checker. Bound tags
// before allocating the decoder's attribute lists. No DTDs, entities
// defined by documents, external character sets or processing requests.
func simpleXML(b []byte) bool {
	for len(b) > 0 {
		at := bytes.IndexByte(b, '<')
		if at < 0 {
			return true
		}
		b = b[at+1:]
		if len(b) == 0 || b[0] == '!' {
			return false
		}
		quote := byte(0)
		extra, end := 0, -1
		for i, c := range b[:min(len(b), 4097)] {
			if c == '<' {
				return false
			}
			if quote != 0 {
				if c == quote {
					quote = 0
				}
				continue
			}
			if c == '>' {
				end = i
				break
			}
			if c == '\'' || c == '"' {
				quote = c
			}
			if c == '=' {
				extra++
				if extra > 64 {
					return false
				}
			}
		}
		if end < 0 {
			return false
		}
		b = b[end+1:]
	}
	return true
}

type visitor func([]string, xml.Token) bool

func walk(ctx context.Context, b []byte, namespace, root string, visit visitor) bool {
	b = bytes.TrimPrefix(b, []byte{0xef, 0xbb, 0xbf})
	if len(b) > maxPart || !simpleXML(b) {
		return false
	}
	dec := xml.NewDecoder(bytes.NewReader(b))
	var stack []string
	started := false
	for n := 0; n < 2000000; n++ {
		if n%256 == 0 && ctx.Err() != nil {
			return false
		}
		tok, e := dec.Token()
		if e == io.EOF {
			return started && len(stack) == 0
		}
		if e != nil {
			return false
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if len(stack) == 0 {
				if started || t.Name.Local != root {
					return false
				}
				started = true
			}
			if t.Name.Space != namespace || len(stack) >= 64 || len(t.Attr) > 64 {
				return false
			}
			for i, a := range t.Attr {
				if len(a.Name.Local) > 128 || len(a.Value) > 4096 {
					return false
				}
				for j := 0; j < i; j++ {
					if t.Attr[j].Name == a.Name {
						return false
					}
				}
			}
			stack = append(stack, t.Name.Local)
			if !visit(stack, t) {
				return false
			}
		case xml.EndElement:
			if len(stack) == 0 || !visit(stack, t) {
				return false
			}
			stack = stack[:len(stack)-1]
		case xml.CharData:
			if len(stack) == 0 {
				if len(bytes.TrimSpace(t)) != 0 {
					return false
				}
			} else if !visit(stack, t) {
				return false
			}
		case xml.ProcInst:
			if n != 0 || started || t.Target != "xml" {
				return false
			}
		default:
			return false
		}
	}
	return false
}

func id(s string) bool {
	if len(s) < 1 || len(s) > 128 {
		return false
	}
	for i, r := range s {
		if r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r == '_' || i > 0 && (r == '-' || r == '.' || r >= '0' && r <= '9') {
			continue
		}
		return false
	}
	return true
}

func (p *Probe) contentTypes(ctx context.Context, b []byte) bool {
	defaults := map[string]string{}
	ok := walk(ctx, b, typeNS, "Types", func(path []string, token xml.Token) bool {
		if t, ok := token.(xml.CharData); ok {
			return len(bytes.TrimSpace(t)) == 0
		}
		t, start := token.(xml.StartElement)
		if !start || len(path) == 1 {
			return true
		}
		media := plain(t, "ContentType")
		if len(path) != 2 || media == "" || len(media) > 256 {
			return false
		}
		switch path[1] {
		case "Override":
			key, ok := strings.CutPrefix(plain(t, "PartName"), "/")
			if !ok || !p.has(key) || p.media[key] != "" {
				return false
			}
			p.media[key] = media
		case "Default":
			key := strings.ToLower(plain(t, "Extension"))
			if key == "" || len(key) > 48 || defaults[key] != "" || len(defaults) >= 256 {
				return false
			}
			defaults[key] = media
		default:
			return false
		}
		return true
	})
	return ok && defaults["rels"] == "application/vnd.openxmlformats-package.relationships+xml"
}

func (p *Probe) relationships(ctx context.Context, b []byte, inside bool) bool {
	ids := map[string]bool{}
	return walk(ctx, b, relNS, "Relationships", func(path []string, token xml.Token) bool {
		if t, ok := token.(xml.CharData); ok {
			return len(bytes.TrimSpace(t)) == 0
		}
		t, start := token.(xml.StartElement)
		if !start || len(path) == 1 {
			return true
		}
		if len(path) != 2 || path[1] != "Relationship" || len(ids) >= maxNames {
			return false
		}
		key, kind, target, mode := plain(t, "Id"), plain(t, "Type"), plain(t, "Target"), plain(t, "TargetMode")
		if !id(key) || ids[key] || kind == "" || mode != "" && mode != "Internal" {
			return false
		}
		ids[key] = true
		if strings.HasPrefix(target, "/") {
			target = target[1:]
		} else if inside {
			target = "xl/" + target
		}
		if !canonical(target) || !p.has(target) {
			return false
		}
		switch kind {
		case office + "/officeDocument":
			if inside || p.hasRoot || target != book {
				return false
			}
			p.hasRoot = true
		case office + "/worksheet":
			if !inside || !sheetPath(target) {
				return false
			}
			p.fromBook[key] = target
		case office + "/sharedStrings":
			if !inside || p.hasShared || target != shared {
				return false
			}
			p.hasShared = true
		default:
			if sheetPath(target) || target == shared || target == book {
				return false
			}
		}
		return true
	})
}
