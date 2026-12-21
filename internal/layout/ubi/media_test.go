package ubi

import (
	"testing"

	c "github.com/zorrozou/dre/internal/contracts"
)

func FuzzMedia(f *testing.F) {
	f.Add([]byte("UBI!"), byte(3))
	f.Add([]byte("UBI#"), byte(1))
	f.Fuzz(func(t *testing.T, x []byte, k byte) {
		var raw [tableSize]byte
		copy(raw[:], x)
		n := 64
		if k&1 != 0 {
			n = len(raw)
		}
		b := raw[:n]
		if k&2 != 0 {
			be.PutUint32(b[n-4:], digest(b[:n-4]))
		}
		ec, e := decodeEC(b, c.UBIOptions{MinIO: 2048, EraseSize: 131072})
		if e == nil && (ec.vid < 64 || ec.data%2048 != 0 || ec.data < ec.vid+64 || ec.data >= 131072) {
			t.Fatal(ec)
		}
		vid, e := decodeVID(b, 17, 126976)
		if e == nil && (vid.size > 126976 || vid.pad >= 126976 || vid.size+vid.pad > 126976 || vid.kind == static && vid.logical >= vid.used) {
			t.Fatal(vid)
		}
		vs, e := volumes(b, 126976, 2048)
		if e == nil {
			for _, v := range vs {
				if v.name == "" || v.pad >= 126976 || v.reserved == 0 || v.reserved > maxLogical {
					t.Fatal(v)
				}
			}
		}
	})
}
