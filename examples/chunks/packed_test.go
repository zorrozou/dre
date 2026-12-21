package chunks_test

import (
	"github.com/zorrozou/dre/pkg/cluster"
	"testing"
)

// Four 14-bit entries are packed in a seven-byte subsection. The
// subsection ends before a separate physical block pointer.
func TestUnalignedIndex(t *testing.T) {
	data := []byte{0x12, 0x40, 0x34, 0x20, 0x01, 0x08, 0x82}
	for i, want := range []uint64{18, 209, 18, 8322} {
		got, e := cluster.ExtractBits(data, uint64(i*14), 14, cluster.LSB0)
		if e != nil || got != want {
			t.Fatal(i, got, want, e)
		}
	}
	if _, e := cluster.ExtractBits(data, 43, 14, cluster.LSB0); e == nil {
		t.Fatal("read into next pointer")
	}
}
