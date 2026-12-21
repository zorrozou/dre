package squashfs

import (
	"encoding/binary"
	"testing"
)

func TestLZOOptions(t *testing.T) {
	if !lzoOptions(nil) {
		t.Fatal("default options")
	}
	for i := 1; i <= 16; i++ {
		if i != 8 && lzoOptions(make([]byte, i)) {
			t.Fatal(i)
		}
	}
	for _, algo := range []uint32{0, 1, 2, 3, 4, 5, 6, 0x100, 0x10000, 0xffffffff} {
		for _, level := range []uint32{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 0x100, 0x10000, 0xffffffff} {
			data := binary.LittleEndian.AppendUint32(nil, algo)
			data = binary.LittleEndian.AppendUint32(data, level)
			allowed := false
			switch algo {
			case 0, 1, 2, 3:
				allowed = level == 0
			case 4:
				allowed = level > 0 && level < 10
			}
			if v := lzoOptions(data); v != allowed {
				t.Fatal(algo, level, v)
			}
		}
	}
}
