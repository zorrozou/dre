package checksums_test

import (
	"bytes"
	"hash/crc32"
	"slices"
	"sync"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// The driver knows which endings to test and where checksums are stored.
// It supplies only those checked byte windows. The gap blocks the second
// ending; a record starting after that gap remains independently readable.
func TestIndexedEnds(t *testing.T) {
	raw := []byte("first-part|overlap|last-part")
	view, e := f.ReaderView("test", "1", bytes.NewReader(raw), int64(len(raw)), []f.Span{{Offset: 14, Length: 3}})
	if e != nil {
		t.Fatal(e)
	}
	for _, poly := range []uint32{crc32.IEEE, crc32.Castagnoli} {
		check := func(start, end int, seed uint32) uint32 {
			return crc32.Update(seed, crc32.MakeTable(poly), raw[start:end])
		}
		windows := []f.Span{{Offset: 17, Length: int64(len(raw) - 17)}, {Length: 22}}
		ends := []f.CRC32End{{End: 10, Expected: check(0, 10, 0)}, {End: 22, Expected: check(0, 22, 0)},
			{End: int64(len(raw)), Expected: check(17, len(raw), 17)}}
		table, e := f.IndexCRC32(t.Context(), view, poly, windows, ends)
		if e != nil {
			t.Fatal(e)
		}
		clear(ends)
		clear(windows)
		got, e := table.Matches(f.Span{Length: 22}, 1, 0, 10)
		if e != nil || !slices.Equal(got.Ends, []int64{10}) || got.FirstGap == nil || *got.FirstGap != (f.Span{Offset: 14, Length: 3}) {
			t.Fatal(got, e)
		}
		if _, e := table.Sum(f.Span{Length: 22}, 0); e != f.ErrGap {
			t.Fatal(e)
		}
		got.Ends[0] = 0
		got.FirstGap.Length = 1
		var wg sync.WaitGroup
		for range 16 {
			wg.Go(func() {
				next := f.Span{Offset: 17, Length: int64(len(raw) - 17)}
				sum, e := table.Sum(next, 17)
				if e != nil || sum != check(17, len(raw), 17) {
					t.Error(sum, e)
				}
				data, e := table.Matches(next, 18, 17, 1)
				if e != nil || len(data.Ends) != 1 || data.Ends[0] != next.End() || data.FirstGap != nil {
					t.Error(data, e)
				}
				again, e := table.Matches(f.Span{Length: 22}, 1, 0, 10)
				if e != nil || again.Ends[0] != 10 || again.FirstGap.Length != 3 {
					t.Error(e)
				}
			})
		}
		wg.Wait()
	}
}
