package ext4

import (
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"testing"
)

func FuzzInlineLinkAdmission(z *testing.F) {
	_, _, b := smallDirectory()
	z.Add(b[44:100], b[160:], uint32(2))
	z.Add(b[44:100], make([]byte, 352), uint32(2))
	z.Fuzz(func(t *testing.T, main, tail []byte, parent uint32) {
		if len(main) > 56 || len(tail) > 352 {
			return
		}
		d, loc, b := smallDirectory()
		copy(b[44:100], main)
		copy(b[160:], tail)
		le.PutUint32(b[40:], parent)
		signDirectory(d, loc, b)
		in, e := d.decodeInode(int64(loc.dir.num), 0, b)
		if e != nil {
			return
		}
		s := scanner{d: d, links: map[uint32][]f.Link{}}
		var pending []directory
		err := s.readDirectory(t.Context(), loc.dir, in, &pending)
		if err != nil {
			if len(s.links) != 0 || len(s.inlineDirs) != 0 || len(pending) != 0 || len(d.committedInline(&loc, b)) != 0 {
				t.Fatal("partial directory admitted")
			}
			return
		}
		if parent != loc.dir.parent {
			t.Fatal("parent mismatch")
		}
		for _, entry := range d.committedInline(&loc, b) {
			found := false
			for _, link := range s.links[entry.id] {
				if link.Proven && link.Visibility == f.Visible {
					found = true
				}
			}
			if !found {
				t.Fatal("historical visible name without corresponding current name")
			}
		}
	})
}
