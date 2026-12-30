package dre

import (
	"strings"
	"unicode"

	"github.com/zorrozou/dre/internal/catalog"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// FileMatch searches confirmed file names in completed filesystem jobs.
// Directory is an exact relative subtree, independent of IgnoreCase.
// Size bounds apply to the file or stream's logical size, inclusive.
// A non-nil MaxSize of zero matches empty objects.
type FileMatch struct {
	Directory  string `json:"directory,omitempty"`
	Name       string `json:"name,omitempty"`
	Contains   string `json:"contains,omitempty"`
	Suffix     string `json:"suffix,omitempty"`
	IgnoreCase bool   `json:"ignore_case,omitempty"`
	MinSize    *int64 `json:"min_size,omitempty"`
	MaxSize    *int64 `json:"max_size,omitempty"`
}

func (m FileMatch) valid() bool {
	names := m.Name != "" || m.Contains != "" || m.Suffix != ""
	if !names && (m.IgnoreCase || m.Directory == "" && m.MinSize == nil && m.MaxSize == nil) {
		return false
	}
	if m.Directory != "" && !catalog.SafePath(m.Directory) || m.Name != "" && (m.Contains != "" || m.Suffix != "" || m.Name == "." || m.Name == "..") {
		return false
	}
	for _, s := range []string{m.Name, m.Contains, m.Suffix} {
		if !f.ValidText(s, 4096) || strings.ContainsAny(s, "/\\:") {
			return false
		}
	}
	return (m.MinSize == nil || *m.MinSize >= 0) && (m.MaxSize == nil || *m.MaxSize >= 0) &&
		(m.MinSize == nil || m.MaxSize == nil || *m.MinSize <= *m.MaxSize)
}

// Use the smallest rune of each SimpleFold cycle. Lowercasing alone
// misses e.g. final sigma. This does not change the reported name and
// deliberately does not normalize, transliterate or interpret globs.
func foldName(s string) string {
	return strings.Map(func(r rune) rune {
		for next := unicode.SimpleFold(r); next != r; next = unicode.SimpleFold(next) {
			if next < r {
				return next
			}
		}
		return r
	}, s)
}

func (m FileMatch) prepared() *FileMatch {
	if m.IgnoreCase {
		m.Name = foldName(m.Name)
		m.Contains = foldName(m.Contains)
		m.Suffix = foldName(m.Suffix)
	}
	return &m
}

func (m *FileMatch) allowsSize(n int64) bool {
	return (m.MinSize == nil || n >= *m.MinSize) && (m.MaxSize == nil || n <= *m.MaxSize)
}

// Called only after checking the plan directory and link proof.
func (m *FileMatch) allowsPath(path string) bool {
	if m.Directory != "" && !strings.HasPrefix(path, m.Directory+"/") {
		return false
	}
	name := path[strings.LastIndexByte(path, '/')+1:]
	if m.IgnoreCase {
		name = foldName(name)
	}
	if m.Name != "" {
		return name == m.Name
	}
	return strings.Contains(name, m.Contains) && strings.HasSuffix(name, m.Suffix)
}
