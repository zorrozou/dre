package ntfs

import (
	"bytes"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"testing"
)

func pairs(body []byte) attribute {
	b := make([]byte, 64+len(body))
	le.PutUint64(b[24:], 4)
	le.PutUint16(b[32:], 64)
	copy(b[64:], body)
	return attribute{nonresident: true, bytes: b, flags: 0x8000, size: 5 * 4096, initialized: 4*4096 + 13}
}
func TestMappingPairs(t *testing.T) {
	g := geometry{cluster: 4096, limit: 24 * 4096}
	ok := []byte{0x11, 2, 7, 1, 1, 0x11, 2, 0xfc, 0}
	runs, e := g.decodeRuns(pairs(ok), "data")
	if e != nil || len(runs) != 4 || runs[0].Physical != 7*4096 || runs[1].State != f.Zero || runs[2].Physical != 3*4096 || runs[2].Length != 4096+13 || runs[3].State != f.Zero || runs[3].Length != 4096-13 {
		t.Fatal(e, runs)
	}
	for _, bad := range [][]byte{nil, {0}, {0x11, 5, 24, 0}, {0x11, 5, 0xff, 0}, {0x11, 0, 1, 0}, {0x11, 6, 1, 0}, {0x11, 5}, {0x10, 1}, {0x99, 1, 1, 0}, ok[:len(ok)-1]} {
		if _, e := g.decodeRuns(pairs(bad), "data"); e == nil {
			t.Fatal(bad)
		}
	}
}
func recordBytes() []byte {
	b := make([]byte, 1024)
	copy(b, []byte("FILE"))
	for o, n := range map[int]uint16{4: 48, 6: 3, 16: 9, 20: 56, 22: 1, 48: 0x5aa5, 50: 0x2112, 52: 0xf0ff, 510: 0x5aa5, 1022: 0x5aa5} {
		le.PutUint16(b[o:], n)
	}
	le.PutUint32(b[24:], 64)
	le.PutUint32(b[28:], 1024)
	le.PutUint32(b[44:], 42)
	le.PutUint32(b[56:], 0xffffffff)
	return b
}
func TestFixups(t *testing.T) {
	b := recordBytes()
	before := bytes.Clone(b)
	r, e := parse(b, 42, geometry{sector: 512, recordSize: 1024})
	if e != nil || u16(r.bytes, 510) != 0x2112 || u16(r.bytes, 1022) != 0xf0ff || !bytes.Equal(before, b) {
		t.Fatal(e)
	}
	for _, at := range []int{0, 4, 6, 20, 28, 44, 48, 510, 1023} {
		bad := bytes.Clone(b)
		bad[at] ^= 1
		if _, e := parse(bad, 42, geometry{sector: 512, recordSize: 1024}); e == nil {
			t.Fatal(at)
		}
	}
}
func FuzzMetadata(t *testing.F) {
	t.Add(recordBytes())
	t.Add([]byte{0x11, 5, 3, 0})
	t.Fuzz(func(t *testing.T, b []byte) {
		if len(b) > 65536 {
			return
		}
		g := geometry{sector: 512, recordSize: int64(len(b)), cluster: 4096, limit: 1 << 30}
		_, _ = parse(b, 42, g)
		_, _ = g.decodeRuns(pairs(b), "data")
		_, _ = parseName(b)
	})
}
