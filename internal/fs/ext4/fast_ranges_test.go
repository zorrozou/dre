package ext4

import (
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Expand a small synthetic file to individual block numbers as an
// independent oracle. A zero entry denotes a proven sparse block.
func FuzzFastMerge(fz *testing.F) {
	fz.Add([]byte{3, 8, 0, 3, 0, 0, 5, 3, 12})
	fz.Add([]byte{5, 2, 0, 1, 0})
	fz.Fuzz(func(t *testing.T, data []byte) {
		if len(data) < 2 || len(data) > 64 {
			return
		}
		const b int64 = 4096
		before, after := int64(data[0]%17), int64(data[1]%17)
		var prior, edits []f.Run
		var want [16]int64
		if before > 0 {
			prior = []f.Run{{Span: f.Span{Length: before * b}, State: f.Data, Member: "m", Physical: 100 * b}}
			for i := int64(0); i < min(before, after); i++ {
				want[i] = 100 + i
			}
		}
		mask := [16]bool{}
		for i := 2; i+2 < len(data); i += 3 {
			pos := int64(data[i] % 16)
			count := int64(data[i+1]%16) + 1
			start := int64(data[i+2])
			for k := pos; k < min(pos+count, after); k++ {
				mask[k] = true
				want[k] = 0
				if start != 0 {
					want[k] = start + k - pos
				}
			}
		}
		for i := int64(0); i < after; i++ {
			if !mask[i] && i < before {
				continue
			}
			if want[i] == 0 {
				edits = append(edits, fcHole(i*b, (i+1)*b))
				continue
			}
			edits = append(edits, f.Run{Span: f.Span{Offset: i * b, Length: b}, State: f.Data, Physical: want[i] * b, Member: "m"})
		}
		runs, e := fastMerge(t.Context(), f.Key{Volume: "vol", Object: "12"}, prior, edits, before*b, after*b)
		if e != nil {
			t.Fatal(e)
		}
		var at int64
		for _, r := range runs {
			if r.Offset != at*b || r.Length <= 0 || r.Length%b != 0 || r.End() > after*b {
				t.Fatal(r)
			}
			for n := int64(0); n < r.Length/b; n++ {
				if want[at] == 0 {
					if r.State != f.Zero {
						t.Fatal("not a hole", at, r)
					}
				} else if r.State != f.Data || r.Physical+n*b != want[at]*b {
					t.Fatal("wrong source", at, r)
				}
				at++
			}
		}
		if at != after {
			t.Fatal("wrong length", at, after)
		}
	})
}

func FuzzFastRoot(fz *testing.F) {
	fz.Add([]byte{0, 0}, uint16(0))
	fz.Fuzz(func(t *testing.T, payload []byte, seed uint16) {
		if len(payload) > 256 {
			return
		}
		b := int64(1024) << ((seed / 256) % 3)
		raw := make([]byte, 256)
		le.PutUint16(raw[40:], 0xf30a)
		le.PutUint16(raw[42:], 1)
		le.PutUint16(raw[44:], 4)
		le.PutUint16(raw[56:], 2)
		le.PutUint32(raw[60:], 44)
		le.PutUint32(raw[28:], uint32(b/256))
		copy(raw[int(seed)%256:], payload)
		in := inode{bytes: raw, size: 2*b - 59, flags: extentFlag}
		runs := []f.Run{{Span: f.Span{Length: b}, Physical: 44 * b, State: f.Data}, {Span: f.Span{Offset: b, Length: b}, Physical: 45 * b, State: f.Data}}
		if e := fastShape(in, runs, b); e == nil {
			if u16(raw, 46) > 1 || u32(raw, 28) != uint32((2+int64(u16(raw, 46)))*b/512) || u16(raw, 116) != 0 {
				t.Fatal("inconsistent sectors accepted")
			}
			runs[1].Physical = runs[0].Physical
			if fastShape(in, runs, b) == nil {
				t.Fatal("physical alias")
			}
		}
	})
}
