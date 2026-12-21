package pages_test

import (
	"bytes"
	"hash/crc32"
	"slices"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Search alternative historical alignments, then let the driver decide
// which pages have a credible identity. A hit alone is not a recovered file.
func TestOldPages(t *testing.T) {
	data := make([]byte, 8192)
	copy(data[8:], "PAGE")
	copy(data[2048+8:], "PAGE")
	copy(data[4096+8:], "PAGE")
	v, err := f.ReaderView("image", "g1", bytes.NewReader(data), int64(len(data)), []f.Span{{Offset: 1536, Length: 1}})
	if err != nil {
		t.Fatal(err)
	}
	plan := f.PagePlan{Sizes: []int64{4096, 1024, 2048}, Marker: []byte("PAGE"), Offset: 8, MaxHits: 6}
	type hit struct{ size, number int64 }
	var seen []hit
	stats, err := f.WalkPages(t.Context(), v, v.Descriptor().Read, plan, func(p f.PageCandidate) error {
		if crc32.ChecksumIEEE(p.Bytes) != crc32.ChecksumIEEE(data[p.Offset:p.End()]) {
			t.Fatal("wrong bytes")
		}
		seen = append(seen, hit{p.Length, p.Number})
		clear(p.Bytes) // later hypotheses must see pristine data
		return nil
	})
	if err != nil || !slices.Equal(seen, []hit{{1024, 0}, {1024, 2}, {2048, 1}, {1024, 4}, {2048, 2}, {4096, 1}}) {
		t.Fatal(err, seen)
	}
	if len(stats) != 3 || stats[0].Hits != 3 || stats[1].Hits != 2 || stats[2].Hits != 1 {
		t.Fatal(stats)
	}
	for _, s := range stats {
		if s.Missing != 1 || s.Missing+s.Readable != int64(len(data))/s.Size {
			t.Fatal(s)
		}
	}
}
