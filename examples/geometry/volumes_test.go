package geometry_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"math/bits"
	"os"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Fixture-specific projections used solely to exercise the copy API.
// These are intentionally not mountability checks or recovery drivers.
func project(kind string, loc f.GeometryCopy, b []byte) ([]byte, string, error) {
	le, be := binary.LittleEndian, binary.BigEndian
	tab := crc32.MakeTable(crc32.Castagnoli)
	switch kind {
	case "ext4":
		if len(b) == 1024 && le.Uint16(b[56:]) == 0xef53 && uint64(le.Uint16(b[90:])) == loc.Slot && le.Uint32(b[100:])&0x400 != 0 && b[0x175] == 1 && le.Uint32(b[1020:]) == ^crc32.Checksum(b[:1020], tab) {
			// Exclude volatile allocator counters, timestamps, state and copy number.
			return bytes.Join([][]byte{b[:8], b[20:44], b[88:90], b[92:120], b[336:340]}, nil), "", nil
		}
	case "xfs":
		if len(b) >= 512 && string(b[:4]) == "XFSB" && int(be.Uint16(b[102:])) == len(b) && be.Uint16(b[100:])&15 == 5 &&
			uint64(be.Uint32(b[84:]))*uint64(be.Uint32(b[4:]))*loc.Slot == uint64(loc.Offset) {
			want := le.Uint32(b[224:])
			clear(b[224:228])
			if want == crc32.Checksum(b, tab) {
				// The root number can be absent in some secondary superblocks.
				return bytes.Join([][]byte{b[:56], b[80:108], b[120:126], b[192:193], b[200:220]}, nil), "", nil
			}
		}
	case "btrfs":
		if len(b) == 4096 && string(b[64:72]) == "_BHRfS_M" && le.Uint64(b[48:]) == uint64(loc.Offset) {
			sum := sha256.Sum256(b[32:])
			if le.Uint16(b[196:]) == 0 && le.Uint32(b) == crc32.Checksum(b[32:], tab) || le.Uint16(b[196:]) == 2 && bytes.Equal(b[:32], sum[:]) {
				// Include the transaction generation, root pointers and device identity.
				clear(b[:32])
				clear(b[48:56])
				return b, "", nil
			}
		}
	case "exfat":
		sector := len(b) / 12
		if sector >= 512 && string(b[3:11]) == "EXFAT   " && int(1)<<b[108] == sector {
			b[106], b[107], b[112] = 0, 0, 0
			var sum uint32
			for j, x := range b[:11*sector] {
				if j != 106 && j != 107 && j != 112 {
					sum = bits.RotateLeft32(sum, -1) + uint32(x)
				}
			}
			for j := 11 * sector; j < len(b); j += 4 {
				if le.Uint32(b[j:]) != sum {
					return nil, "bad boot checksum", nil
				}
			}
			return b[:11*sector], "", nil
		}
	}
	return nil, "unsupported fixture or invalid local evidence", nil
}

func TestFormattedGeometry(t *testing.T) {
	path := os.Getenv("DRE_GEOMETRY")
	if path == "" || os.Getenv("DRE_REMOTE_LAB") != "1" {
		t.Skip("requires isolated test fixtures")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var fixtures []struct {
		Kind, Path string
		Size       int64
		Slots      []f.GeometryCopy
		Hashes     []string
	}
	if err = json.Unmarshal(raw, &fixtures); err != nil || len(fixtures) == 0 {
		t.Fatal(err)
	}
	for _, x := range fixtures {
		t.Run(x.Kind, func(t *testing.T) {
			fd, e := os.Open(x.Path)
			if e != nil {
				t.Fatal(e)
			}
			defer fd.Close()
			checkAltered(t, fd, x.Kind, x.Size, x.Slots)
			for _, gap := range []bool{false, true} {
				var gaps []f.Span
				expected := len(x.Slots)
				if gap {
					gaps = []f.Span{{Offset: x.Slots[0].End() - 1, Length: 1}}
					expected--
				}
				v, e := f.ReaderView("volume", "sample", fd, x.Size, gaps)
				if e != nil {
					t.Fatal(e)
				}
				r, e := f.CheckGeometry(t.Context(), v, x.Slots, 2, func(_ context.Context, p f.GeometryCopy, b []byte) ([]byte, string, error) {
					return project(x.Kind, p, b)
				})
				if e != nil || r.Conflict || r.Usable != expected || (r.LayoutSHA256 == "") != (expected < 2) || len(r.Proofs) != len(x.Hashes) {
					t.Fatalf("gap=%v %s: %+v %v", gap, x.Path, r, e)
				}
				for i, p := range r.Proofs {
					if gap && i == 0 {
						if p.Verdict != f.ReplicaUnavailable || p.PageSHA256 != "" {
							t.Fatal(p)
						}
						continue
					}
					if p.PageSHA256 != x.Hashes[i] || p.LayoutSHA256 == "" || p.Verdict != f.ReplicaChecked {
						t.Fatal(i, p)
					}
				}
			}
		})
	}
}

// Inject alternate bytes into the test view only. Source files stay read-only.
type alteredSlot struct {
	*os.File
	at   int64
	data []byte
}

func (a alteredSlot) ReadAt(p []byte, off int64) (int, error) {
	n, e := a.File.ReadAt(p, off)
	lo, hi := max(off, a.at), min(off+int64(n), a.at+int64(len(a.data)))
	if lo < hi {
		copy(p[lo-off:hi-off], a.data[lo-a.at:hi-a.at])
	}
	return n, e
}

func checkAltered(t *testing.T, file *os.File, kind string, size int64, slots []f.GeometryCopy) {
	t.Helper()
	raw := make([]byte, slots[0].Length)
	if _, err := file.ReadAt(raw, slots[0].Offset); err != nil {
		t.Fatal(err)
	}
	le := binary.LittleEndian
	tab := crc32.MakeTable(crc32.Castagnoli)
	for _, recompute := range []bool{false, true} {
		b := bytes.Clone(raw)
		switch kind {
		case "ext4":
			b[104] ^= 1
			if recompute {
				le.PutUint32(b[1020:], ^crc32.Checksum(b[:1020], tab))
			}
		case "xfs":
			b[32] ^= 1
			if recompute {
				clear(b[224:228])
				le.PutUint32(b[224:], crc32.Checksum(b, tab))
			}
		case "btrfs":
			// Different transaction with a valid local checksum.
			b[72] ^= 1
			if recompute {
				if le.Uint16(b[196:]) == 2 {
					sum := sha256.Sum256(b[32:])
					copy(b, sum[:])
				} else {
					le.PutUint32(b, crc32.Checksum(b[32:], tab))
				}
			}
		case "exfat":
			b[100] ^= 1
			if recompute {
				end := len(b) / 12 * 11
				var checksum uint32
				for i, x := range b[:end] {
					if i != 106 && i != 107 && i != 112 {
						checksum = (checksum>>1 | checksum<<31) + uint32(x)
					}
				}
				for i := end; i < len(b); i += 4 {
					le.PutUint32(b[i:], checksum)
				}
			}
		default:
			t.Fatal(kind)
		}
		v, e := f.ReaderView("volume", "altered", alteredSlot{file, slots[0].Offset, b}, size, nil)
		if e != nil {
			t.Fatal(e)
		}
		result, e := f.CheckGeometry(t.Context(), v, slots, 2, func(_ context.Context, p f.GeometryCopy, b []byte) ([]byte, string, error) {
			return project(kind, p, b)
		})
		if e != nil || result.Conflict != recompute {
			t.Fatal(result, e)
		}
		if recompute {
			if result.Usable != len(slots) || result.LayoutSHA256 != "" || result.Proofs[0].Verdict != f.ReplicaChecked {
				t.Fatal(result)
			}
		} else if result.Usable != len(slots)-1 || result.Proofs[0].Verdict != f.ReplicaRejected || (result.LayoutSHA256 == "") != (len(slots) < 3) {
			t.Fatal(result)
		}
	}
}
