package inventory_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"hash/crc32"
	"os"
	"path/filepath"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	h "github.com/zorrozou/dre/pkg/history"
	i "github.com/zorrozou/dre/pkg/inventory"
)

// Only the checksum records are produced by Hadoop. The block list,
// generation stamps and sidecar-to-object association are fixture facts.
func TestHadoop(t *testing.T) {
	d := os.Getenv("DRE_HDFS_UNITS")
	if d == "" {
		t.Skip("optional Hadoop 3.5.0 lab test")
	}
	if os.Getenv("DRE_REMOTE_LAB") != "1" || !filepath.IsAbs(d) {
		t.Fatal("designated lab only")
	}
	dir, e := os.OpenRoot(d)
	if e != nil {
		t.Fatal(e)
	}
	defer dir.Close()
	want, e := dir.ReadFile("block")
	if e != nil || len(want) != 512*1024+73 {
		t.Fatal(e)
	}
	data, e := dir.ReadFile("sidecars")
	if e != nil {
		t.Fatal(e)
	}
	good := key(t, "block-pool", "blk_1073741825", "gs-7")
	stale := key(t, "block-pool", "blk_1073741825", "gs-6")
	w := f.Span{Length: int64(len(want))}
	be := binary.BigEndian
	units := 0
	for k := range 6 {
		if len(data) < 11 {
			t.Fatal(k)
		}
		length := int(be.Uint32(data))
		if length+4 > len(data) || length < 7 {
			t.Fatal(k)
		}
		b := data[4 : 4+length]
		data = data[4+length:]
		unit := int64(be.Uint32(b[3:]))
		if be.Uint16(b) != 1 || int(b[2]) != k/3+1 || unit != []int64{512, 1024, 4096}[k%3] || int64(len(b)) != 7+4*((w.Length+unit-1)/unit) {
			t.Fatal(k)
		}
		sums := b[7:]
		table := crc32.MakeTable([]uint32{crc32.IEEE, crc32.Castagnoli}[k/3])
		verify := func(_ context.Context, id i.Key, s f.Run, p []byte) (string, error) {
			if id != good || s.Offset%unit != 0 || s.Length != min(unit, w.Length-s.Offset) {
				return "", f.ErrCorrupt
			}
			if be.Uint32(sums[4*(s.Offset/unit):]) != crc32.Checksum(p, table) {
				return "chunk checksum", nil
			}
			return "", nil
		}
		bad := bytes.Clone(want)
		bad[unit+1] ^= 1
		for _, alsoBad := range []bool{false, true} {
			second := bytes.Clone(want)
			if alsoBad {
				second[unit+3] ^= 1
			}
			v, e := f.NewVolume("collected", "frozen", []f.Member{
				source(t, "first", bad, nil),
				source(t, "second", second, []f.Span{{Offset: w.Length - 1, Length: 1}}),
				// A correct older copy must never fill a hole in the selected version.
				source(t, "old", want, nil),
			})
			if e != nil {
				t.Fatal(e)
			}
			m, e := i.New(t.Context(), v, "checkpoint-203", []i.Entry{
				{Key: good, Size: w.Length, Unit: unit, State: h.Present, Copies: []i.Location{location("first", 0), location("second", 0)}},
				{Key: stale, Size: w.Length, Unit: unit, State: h.Present, Copies: []i.Location{location("old", 0)}},
			})
			if e != nil {
				t.Fatal(e)
			}
			out, e := m.Resolve(t.Context(), w, []i.Part{{Key: good, Span: w}}, verify)
			if e != nil || len(out) != len(sums)/4 {
				t.Fatal(e)
			}
			var runs []f.Run
			for j, r := range out {
				if r.Part.Key != good || r.Run.Member == "old" {
					t.Fatal(j)
				}
				if j == 1 {
					if r.Copies[0].Verdict != f.ReplicaRejected || alsoBad && (r.Run.State != f.Missing || r.State != h.Unavailable) || !alsoBad && r.Run.Member != "second" {
						t.Fatal(j, r)
					}
				} else if r.Run.Member != "first" || r.State != h.Present {
					t.Fatal(j, r)
				}
				runs = append(runs, r.Run)
			}
			if last := out[len(out)-1]; last.Run.Length != 73 || last.Copies[1].Verdict != f.ReplicaUnavailable {
				t.Fatal("short tail")
			}
			view, e := v.Map("verified", w.Length, runs)
			if e != nil {
				t.Fatal(e)
			}
			if !alsoBad {
				got, ok, e := f.Exact(t.Context(), view, 0, w.Length)
				if e != nil || !ok || !bytes.Equal(got, want) {
					t.Fatal(k, e)
				}
				units += len(runs)
			} else {
				if _, ok, e := f.Exact(t.Context(), view, unit, unit); e != nil || ok {
					t.Fatal(k, e)
				}
				got, ok, e := f.Exact(t.Context(), view, 2*unit, w.Length-2*unit)
				if e != nil || !ok || !bytes.Equal(got, want[2*unit:]) {
					t.Fatal(k, e)
				}
			}
		}
	}
	if len(data) != 0 || units != 3334 {
		t.Fatal(len(data), units)
	}
	t.Logf("INV Hadoop 6 sidecars %d units, each recovered %d bytes; 6 dual failures isolated", units, len(want))
}
