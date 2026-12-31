package ext4

import (
	"reflect"
	"testing"
)

func TestDirectoryFileHistoryFilter(t *testing.T) {
	before := parentVersion{data: make([]byte, 128)}
	for i, s := range []string{"absent", "remains", "renamed", "replaced", "link", "link2", "subdir", "unknown"} {
		no := uint32(i + 10)
		if i == 5 {
			no--
		}
		before.names = append(before.names, committedName{number: no, at: 12 * i, name: s})
		before.data[12*i+7] = 1
	}
	before.data[12*6+7] = 2
	before.data[12*7+7] = 0
	after := parentVersion{names: []committedName{{number: 11, name: "remains"}, {number: 12, name: "new"}, {number: 40, name: "replaced"}}}
	if got := removedFileNames(before, after); !reflect.DeepEqual(got, before.names[:1]) {
		t.Fatal(got)
	}
}

func FuzzDirectoryFileHistoryFilter(f *testing.F) {
	f.Add([]byte{3, 1, 1, 4, 1, 1, 4, 3, 2, 4, 4, 6})
	f.Add([]byte{3, 2, 3, 3, 1, 2, 3, 1, 1})
	f.Fuzz(func(t *testing.T, b []byte) {
		if len(b) < 3 || len(b) > 180 {
			return
		}
		before := parentVersion{data: make([]byte, 8*len(b))}
		var after parentVersion
		for i := 0; i+2 < len(b); i += 3 {
			x := committedName{number: uint32(b[i]%17) + 1, name: string([]byte{b[i+1]}), at: i * 8}
			if b[i+2]&4 != 0 {
				after.names = append(after.names, x)
			} else {
				before.data[x.at+7] = b[i+2] % 4
				before.names = append(before.names, x)
			}
		}
		var want []committedName
		for _, x := range before.names {
			ok := before.data[x.at+7] == 1
			for _, y := range before.names {
				if x.at != y.at && x.number == y.number {
					ok = false
				}
			}
			for _, y := range after.names {
				if x.number == y.number || x.name == y.name {
					ok = false
				}
			}
			if ok {
				want = append(want, x)
			}
		}
		if got := removedFileNames(before, after); !reflect.DeepEqual(want, got) {
			t.Fatal(want, got)
		}
	})
}
