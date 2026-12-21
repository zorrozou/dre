package geometry_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"hash/crc32"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Slots have independent counters and checksums. The volume identity and
// dimensions are encoded together at [8:20]. The counter is never used to
// choose a newer filesystem state.
func TestIndependentHeaders(t *testing.T) {
	const length = 32
	var positions []f.GeometryCopy
	data := make([]byte, 4*length)
	for i := 0; i < 4; i++ {
		positions = append(positions, f.GeometryCopy{Slot: uint64(i), Span: f.Span{Offset: int64(i) * length, Length: length}})
		page := data[i*length:][:length]
		copy(page, "HEAD")
		page[4] = byte(i)
		copy(page[8:20], "VOL000000001")
		page[22] = byte(i * 10)
		binary.LittleEndian.PutUint32(page[28:], crc32.ChecksumIEEE(page[:28]))
	}
	data[5]++ // damage one copy without touching the others
	inspect := func(_ context.Context, loc f.GeometryCopy, raw []byte) ([]byte, string, error) {
		if string(raw[:4]) != "HEAD" || uint64(raw[4]) != loc.Slot || binary.LittleEndian.Uint32(raw[28:]) != crc32.ChecksumIEEE(raw[:28]) {
			return nil, "invalid slot or checksum", nil
		}
		return raw[8:20], "", nil
	}
	for _, conflict := range []bool{false, true} {
		if conflict {
			data[3*length+10]++
			binary.LittleEndian.PutUint32(data[4*length-4:], crc32.ChecksumIEEE(data[3*length:4*length-4]))
		}
		v, err := f.ReaderView("disk", "capture", bytes.NewReader(data), int64(len(data)), nil)
		if err != nil {
			t.Fatal(err)
		}
		r, err := f.CheckGeometry(t.Context(), v, positions, 2, inspect)
		if err != nil || r.Conflict != conflict || r.Usable != 3 || (r.LayoutSHA256 == "") != conflict ||
			r.Proofs[0].Verdict != f.ReplicaRejected || r.Proofs[1].PageSHA256 == r.Proofs[2].PageSHA256 ||
			r.Proofs[1].LayoutSHA256 != r.Proofs[2].LayoutSHA256 {
			t.Fatal(r, err)
		}
	}
}
