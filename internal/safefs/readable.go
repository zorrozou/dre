package safefs

import (
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	readablePrefix = "DRE-"
	maxTitleBytes  = 80
	trimSuffix     = ".trimmed"
)

func titleRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' || r == '.'
}

// title is a display hint, never a path. Retain letters and decimal
// digits in their original script. Collapse unsupported runs and trim
// leading and trailing punctuation. Never split a UTF-8 code point.
func title(s string, limit int) string {
	var b strings.Builder
	sep := false
	for _, r := range s {
		if !titleRune(r) {
			sep = b.Len() > 0
			continue
		}
		if b.Len() == 0 && (r == '.' || r == '_' || r == '-') {
			continue
		}
		n := utf8.RuneLen(r)
		if sep {
			n++
		}
		if b.Len()+n > limit {
			break
		}
		if sep {
			b.WriteByte('_')
			sep = false
		}
		b.WriteRune(r)
	}
	return strings.TrimRight(b.String(), "._-")
}

func fileKey(s string) bool {
	if !Name(s) {
		return false
	}
	i := strings.LastIndexByte(s, '-')
	if i < 1 || len(s)-i-1 != 64 {
		return false
	}
	for _, r := range s[i+1:] {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return false
		}
	}
	return true
}

// ReadableName retains the full candidate ID and the neutral .bin
// suffix. Leave room for an optional additional .trimmed receipt.
func ReadableName(id, leaf, stream string) string {
	fallback := id + ".bin"
	if !fileKey(id) || !utf8.ValidString(leaf) || !utf8.ValidString(stream) {
		return fallback
	}
	suffix := "+" + id + ".bin"
	n := min(maxTitleBytes, 200-len(readablePrefix)-len(suffix)-len(trimSuffix))
	addition := ""
	if stream != "" {
		s := title(stream, 24)
		if s == "" {
			return fallback
		}
		addition = "-stream-" + s
	}
	stem := title(leaf, n-len(addition))
	if stem == "" {
		return fallback
	}
	return readablePrefix + stem + addition + suffix
}

// Only a single component with the generated grammar is admitted to
// delivery. Names used for job control and temporary files stay stricter.
func readableName(s string) bool {
	if len(s) > 200 || !strings.HasPrefix(s, readablePrefix) || !utf8.ValidString(s) || !filepath.IsLocal(s) || filepath.Base(s) != s {
		return false
	}
	raw := strings.TrimSuffix(s, trimSuffix)
	if len(raw)+len(trimSuffix) > 200 || !strings.HasSuffix(raw, ".bin") {
		return false
	}
	stem, id, ok := strings.Cut(strings.TrimSuffix(raw[len(readablePrefix):], ".bin"), "+")
	return ok && stem != "" && len(stem) <= maxTitleBytes && title(stem, maxTitleBytes) == stem && fileKey(id)
}

// DeliveryName excludes fixed raw device output names.
func DeliveryName(s string) bool { return Name(s) || readableName(s) }
