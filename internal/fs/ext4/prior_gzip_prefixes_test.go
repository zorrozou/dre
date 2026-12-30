package ext4

import (
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestGzipPrefixCoverage(t *testing.T) {
	segment := func(logical, physical, length int64) f.Run {
		return f.Run{Span: f.Span{Offset: logical, Length: length}, Physical: physical, State: f.Data}
	}
	a, b, c := segment(0, 300, 4), segment(4, 120, 2), segment(6, 400, 6)
	var s rawSearch
	add := func(r ...f.Run) {
		if e := s.rememberShort(r); e != nil {
			t.Fatal(e)
		}
	}
	add(a)
	add(a, b)
	add(a, b)
	add(a, b, segment(6, 400, 3))
	add(a, segment(4, 630, 2))
	add(a, segment(4, 700, 2), c)
	add(a, b, segment(6, 400, 2))
	if len(s.shortArchive) != 5 {
		t.Fatal(s.shortArchive)
	}
	s.shortArchive.cover([]f.Run{a, b, c})
	if len(s.shortArchive) != 2 {
		t.Fatal("shared first run concealed a distinct later mapping", s.shortArchive)
	}
	s.shortArchive.cover([]f.Run{a, segment(4, 630, 2)})
	if len(s.shortArchive) != 1 {
		t.Fatal(s.shortArchive)
	}
	s.shortArchive.cover([]f.Run{a, segment(4, 700, 2), segment(6, 400, 5)})
	if len(s.shortArchive) != 1 {
		t.Fatal("shorter continuation", s.shortArchive)
	}
	s.shortArchive.cover([]f.Run{a, segment(4, 700, 2), c})
	if len(s.shortArchive) != 0 {
		t.Fatal("unresolved complete prefix", s.shortArchive)
	}
	b.State = f.Zero
	if s.rememberShort([]f.Run{a, b}) != f.ErrCorrupt || s.rememberShort(nil) != f.ErrCorrupt {
		t.Fatal("accepted missing data")
	}
}

func FuzzGzipPrefixCoverage(fuzz *testing.F) {
	fuzz.Add([]byte{4, 7, 6}, []byte{4, 7, 6, 2}, uint16(1), uint16(600))
	fuzz.Add([]byte{4, 7, 6}, []byte{4, 8, 6}, uint16(5), uint16(1))
	fuzz.Add([]byte{2}, []byte{2}, uint16(1000), uint16(4))
	fuzz.Fuzz(func(t *testing.T, short, whole []byte, x, y uint16) {
		if len(short) < 1 || len(whole) < 1 || len(short) > 128 || len(whole) > 128 {
			return
		}
		build := func(in []byte, tail uint16) []f.Run {
			var v []f.Run
			for i, p := range in {
				v = append(v, f.Run{Span: f.Span{Offset: int64(i) * 65536, Length: 65536}, Physical: int64(p) * 131072, State: f.Data})
			}
			v[len(v)-1].Length = int64(tail) + 1
			return v
		}
		var s rawSearch
		if e := s.rememberShort(build(short, x)); e != nil {
			t.Fatal(e)
		}
		s.shortArchive.cover(build(whole, y))
		match := len(short) <= len(whole) && string(short) == string(whole[:len(short)]) && (len(short) < len(whole) || x <= y)
		if match != (len(s.shortArchive) == 0) {
			t.Fatal("coverage mismatch", short, whole, x, y)
		}
	})
}
