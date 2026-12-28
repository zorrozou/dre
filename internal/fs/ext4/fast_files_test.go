package ext4

import (
	"testing"

	"github.com/zorrozou/dre/internal/fs/ext4/fast"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Compare the interval sweep with all pairs, including nested ranges
// and several reservations belonging to the same lifetime.
func FuzzFastOwnership(fz *testing.F) {
	fz.Add([]byte{0, 1, 255, 0, 1, 3, 1, 2, 3, 2, 3, 1, 3, 240, 30})
	fz.Add([]byte{0, 0, 1, 1, 1, 1})
	fz.Fuzz(func(t *testing.T, b []byte) {
		if len(b) > 384 {
			return
		}
		var files [16]fastFile
		x := fastScan{}
		for len(b) >= 3 {
			i := b[0] % 16
			n := int64(b[1])
			x.claims = append(x.claims, fastClaim{n, n + 1 + int64(b[2]), &files[i]})
			b = b[3:]
		}
		conflicts := map[*fastFile]bool{}
		for i, c := range x.claims {
			for _, d := range x.claims[:i] {
				if c.owner != d.owner && c.start < d.end && d.start < c.end {
					conflicts[c.owner] = true
					conflicts[d.owner] = true
				}
			}
		}
		x.ownership()
		for i := range files {
			if files[i].conflict != conflicts[&files[i]] {
				t.Fatalf("ownership %d at %v", i, x.claims)
			}
		}
	})
}

func FuzzFastInode(fz *testing.F) {
	b := make([]byte, 160)
	le.PutUint16(b, 0x81a4)
	le.PutUint32(b[4:], 37)
	le.PutUint16(b[26:], 1)
	le.PutUint32(b[32:], inlineFlag)
	le.PutUint32(b[100:], 77)
	le.PutUint16(b[128:], 32)
	fz.Add(b, uint16(4))
	fz.Add(make([]byte, 256), uint16(99))
	fz.Fuzz(func(t *testing.T, b []byte, pos uint16) {
		if len(b) < 128 || len(b) > 256 {
			return
		}
		h := history{mapping: []f.Run{{Span: f.Span{Length: 4096}, Physical: 8192}}}
		d := disk{geometry: geometry{inodeSize: 256, metadata: true}}
		x := fastScan{r: &replayState{h: &h}, s: &scanner{d: &d}}
		rec := fast.Record{Kind: fast.Inode, Offset: int64(pos), Value: append([]byte{13, 0, 0, 0}, b...)}
		in, e := x.recorded(13, rec)
		if e == nil && (!fastRegular(in) || in.loc != 8192+int64(pos)+4 || in.loc+int64(len(b)) > 12288) {
			t.Fatal("invalid record source")
		}
	})
}
