package conformance_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"testing"

	"github.com/zorrozou/dre/examples/tinyfs"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	ft "github.com/zorrozou/dre/pkg/fsdrivertest"
)

// Build an image independently of the parser, with the same object in
// different snapshots, one empty file, and two unreadable metadata rows.
func TestContributor(t *testing.T) {
	raw := make([]byte, 1024)
	copy(raw, "TFS1")
	binary.LittleEndian.PutUint32(raw[4:], 5)
	binary.LittleEndian.PutUint64(raw[8:], 42)
	want := map[f.Key]string{}
	for i, item := range []string{"first", "next", "row2", "row3", ""} {
		record := raw[16+96*i:]
		record[0] = 3
		record[1] = 1
		off := 512 + 32*i
		for j, value := range []int{7, 3, i + 1, off, len(item)} {
			binary.LittleEndian.PutUint32(record[4+4*j:], uint32(value))
		}
		copy(record[24:], "a")
		copy(raw[off:], item)
		if i == 2 || i == 3 {
			continue
		}
		key := f.Key{Volume: "2a", Object: "7", Generation: "3", Snapshot: fmt.Sprint(i + 1)}
		want[key] = fmt.Sprintf("%x", sha256.Sum256([]byte(item)))
	}
	v, err := f.ReaderView("data", "1", bytes.NewReader(raw), 1024, []f.Span{{Offset: 16 + 2*96, Length: 192}})
	if err != nil {
		t.Fatal(err)
	}
	vol, err := f.NewVolume("lab", "1", []f.Member{{ID: "data", Role: "data", Version: "1", Size: 1024, View: v}})
	if err != nil {
		t.Fatal(err)
	}
	report, err := ft.Check(t.Context(), tinyfs.Driver{}, vol, ft.Options{BatchSize: 2, Digests: want})
	if err != nil {
		t.Fatal(err)
	}
	if report.Objects != 3 || report.Verified != 3 || report.VerifiedBytes != 9 || report.Issues != 2 || report.Batches != 3 || report.Reopens != 3 {
		t.Fatal(report)
	}
}
