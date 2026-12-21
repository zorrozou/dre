package replicas_test

import (
	"bytes"
	"context"
	"hash/crc32"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// All three offsets describe the same logical page at the same generation.
// The driver supplies the expected checksum independently of these bytes.
func TestReadCopies(t *testing.T) {
	raw := []byte("bad!goodgood")
	src, e := f.ReaderView("image", "7", bytes.NewReader(raw), 12, []f.Span{{Offset: 5, Length: 1}})
	if e != nil {
		t.Fatal(e)
	}
	v, e := f.NewVolume("example", "7", []f.Member{{ID: "data", Role: "data", Version: "7", View: src, Size: 12}})
	if e != nil {
		t.Fatal(e)
	}
	page := f.Span{Offset: 65536, Length: 4}
	var copies []f.Run
	for i := 0; i < 3; i++ {
		copies = append(copies, f.Run{Span: page, State: f.Data, Member: "data", Physical: int64(4 * i)})
	}
	expected := crc32.ChecksumIEEE([]byte("good"))
	verify := func(_ context.Context, _ f.Run, b []byte) (string, error) {
		if crc32.ChecksumIEEE(b) != expected {
			return "page checksum mismatch", nil
		}
		return "", nil
	}
	pick, e := v.ReadReplicas(t.Context(), page, copies, verify)
	if e != nil || pick.Conflict || pick.Usable != 1 || pick.Source != copies[2] || string(pick.Bytes) != "good" {
		t.Fatal(pick, e)
	}
	if pick.Proofs[0].Verdict != f.ReplicaRejected || pick.Proofs[1].Verdict != f.ReplicaUnavailable || pick.Proofs[2].Verdict != f.ReplicaChecked {
		t.Fatal(pick)
	}
	unknown, e := v.ReadReplicas(t.Context(), page, copies, nil)
	if e != nil || !unknown.Conflict || unknown.Bytes != nil || unknown.Source != (f.Run{}) || unknown.Usable != 2 || unknown.Proofs[0].Verdict != f.ReplicaUnchecked {
		t.Fatal(unknown, e)
	}
}
