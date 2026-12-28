package ext4

import (
	"context"
	"encoding/binary"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestDirectoryRows(t *testing.T) {
	ctx := context.Background()
	s := dirSurvey{ctx: ctx, d: &disk{geometry: geometry{block: 1024, inodes: 128, filetype: true}}}
	b := make([]byte, 1024)
	set := func(at, id, n int, name string) {
		binary.LittleEndian.PutUint32(b[at:], uint32(id))
		binary.LittleEndian.PutUint16(b[at+4:], uint16(n))
		b[at+6], b[at+7] = byte(len(name)), 2
		copy(b[at+8:], name)
	}
	set(0, 20, 12, ".")
	set(12, 2, 1012, "..")
	if id, parent, ok := s.dots(b); !ok || id != 20 || parent != 2 || s.rows(b, -1) != nil {
		t.Fatal(id, parent, ok)
	}
	// Unsupported type and an aligned length beyond the block.
	b[7] = 9
	if _, _, ok := s.dots(b); ok || s.rows(b, -1) != f.ErrCorrupt {
		t.Fatal("bad type")
	}
	b[7] = 2
	set(12, 2, 1016, "..")
	if _, _, ok := s.dots(b); ok || s.rows(b, -1) != f.ErrCorrupt {
		t.Fatal("bad length")
	}
	s.d.filetype = false
	set(12, 2, 1012, "..")
	b[7], b[19] = 0, 0
	if _, _, ok := s.dots(b); !ok || s.rows(b, -1) != nil {
		t.Fatal("old directory")
	}
	s.opts.Limit = 1
	s.report.Pages = []f.DirectoryPage{{}}
	if s.room() != f.ErrBudget {
		t.Fatal("unbounded records")
	}
}

func FuzzDirectoryPage(fz *testing.F) {
	fz.Add([]byte{14, 0, 0, 0, 12, 0, 1, 2, '.', 0, 0, 0, 2, 0, 0, 0, 12, 0, 2, 2, '.', '.', 0, 0}, true)
	fz.Add(make([]byte, 1024), false)
	fz.Fuzz(func(t *testing.T, b []byte, typed bool) {
		if len(b) > 65536 {
			return
		}
		s := dirSurvey{ctx: t.Context(), d: &disk{geometry: geometry{block: 65536, inodes: 8192, filetype: typed}}}
		_, _, valid := s.dots(b)
		if valid && (len(b) < 24 || string(b[20:22]) != "..") {
			t.Fatal("unbounded root")
		}
		_ = s.rows(b, -1)
		_ = directoryIndex(b, 1, true)
		_ = checkedLeaf(b, 1)
	})
}
