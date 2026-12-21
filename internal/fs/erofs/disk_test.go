package erofs

import (
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestBoundSlots(t *testing.T) {
	primary := f.Slot{ID: "data", Role: "data", Size: 4096}
	one := f.Slot{ID: "one", Role: "erofs-1", Size: 16384}
	two := f.Slot{ID: "two", Role: "erofs-2", Missing: true, Size: 8192}
	d := Driver{}
	if e := d.ValidateMembers([]f.Slot{two, primary, one}); e != nil {
		t.Fatal(e)
	}
	for _, slots := range [][]f.Slot{{}, {two, one}, {primary, two}, {primary, one, one}, {primary, primary}, {primary, {ID: "one", Role: "erofs-01", Size: 1}}, {primary, {ID: "one", Role: "erofs-+1", Size: 1}}, {primary, {ID: "one", Role: "erofs-1", Size: 0}}, {primary, {ID: "two", Role: "erofs-1", Size: 1}, two}} {
		if e := d.ValidateMembers(slots); e == nil {
			t.Fatal(slots)
		}
	}
}
func FuzzDirectory(fz *testing.F) {
	raw := make([]byte, 28)
	raw[8] = 24
	raw[20] = 26
	copy(raw[24:], "aabb")
	fz.Add(raw)
	fz.Fuzz(func(t *testing.T, b []byte) {
		if len(b) > 65536 {
			return
		}
		rows, e := unpack(b, 8)
		if e != nil {
			return
		}
		prev := ""
		for i, x := range rows {
			if x.at != int64(8+i*12) || x.name <= prev || len(x.name) > 255 || x.kind > 7 || int(u16(b[i*12+8:])) < len(rows)*12 {
				t.Fatal(x)
			}
			prev = x.name
		}
	})
}
