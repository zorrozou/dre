package ext4

import (
	"bytes"
	"context"
	"errors"
	"math"
	"slices"
	"strings"
	"testing"
)

func smallDirectory() (*disk, inlineDir, []byte) {
	d := &disk{geometry: geometry{inlineData: true, inodes: 64, inodeSize: 512, block: 1024, metadata: true, filetype: true, seed: 0xcdabcdab}}
	b := make([]byte, 512)
	le.PutUint16(b, modeDir)
	le.PutUint32(b[4:], 124)
	le.PutUint16(b[26:], 2)
	le.PutUint32(b[32:], inlineFlag)
	le.PutUint32(b[40:], 2)
	le.PutUint32(b[100:], 23)
	le.PutUint16(b[128:], 32)
	le.PutUint32(b[144:], 103)
	le.PutUint32(b[160:], 0xea020000)
	b[164], b[165] = 4, 7
	le.PutUint16(b[166:], 448-164)
	le.PutUint32(b[172:], 64)
	copy(b[180:], "data")
	for _, row := range []struct {
		at, step int
		id       uint32
		name     string
	}{{44, 56, 15, "one"}, {448, 64, 20, "two"}} {
		le.PutUint32(b[row.at:], row.id)
		le.PutUint16(b[row.at+4:], uint16(row.step))
		b[row.at+6], b[row.at+7] = byte(len(row.name)), 1
		copy(b[row.at+8:], row.name)
	}
	dir := inlineDir{dir: directory{num: 12, parent: 2}, id: identity(inode{gen: 23, bytes: b})}
	return d, dir, b
}
func signDirectory(d *disk, dir inlineDir, b []byte) {
	seed := numbered(numbered(d.seed, dir.dir.num), u32(b, 100))
	clear(b[124:126])
	clear(b[130:132])
	sum := rawCRC(seed, b)
	le.PutUint16(b[124:], uint16(sum))
	le.PutUint16(b[130:], uint16(sum>>16))
}
func TestCommittedInlineNames(t *testing.T) {
	d, dir, src := smallDirectory()
	signDirectory(d, dir, src)
	want := []inlineEntry{{15, "one"}, {20, "two"}}
	if got := d.committedInline(&dir, src); !slices.Equal(want, got) {
		t.Fatal(got)
	}
	for _, bad := range []string{"duplicate", "crossing", "parent", "generation", "time", "CRC", "invalid", "zero", "range", "attribute", "size", "encrypted", "kind", "end", "unknown"} {
		b := bytes.Clone(src)
		l := dir
		switch bad {
		case "duplicate":
			copy(b[456:], "one")
		case "crossing":
			le.PutUint16(b[48:], 60)
		case "parent":
			b[40]++
		case "generation":
			b[100]++
		case "time":
			b[144]++
		case "invalid":
			b[456] = '/'
		case "zero":
			b[50] = 0
		case "range":
			le.PutUint32(b[44:], 65)
		case "attribute":
			b[165] = 8
		case "size":
			b[4]++
		case "encrypted":
			le.PutUint32(b[32:], inlineFlag|encryptedFlag)
		case "kind":
			le.PutUint16(b, modeFile)
		case "end":
			l.offset = math.MaxInt64
		case "unknown":
			l.id = lifetime{}
			clear(b[100:104])
			clear(b[144:152])
		}
		signDirectory(d, l, b)
		if bad == "CRC" {
			b[250] ^= 1
		}
		if got := d.committedInline(&l, b); len(got) > 0 {
			t.Fatal(bad, got)
		}
	}
	// Slack is inside the first live record. A stale child number
	// there must not be emitted as an additional committed name.
	copy(src[60:76], src[448:464])
	le.PutUint16(src[64:], 16)
	signDirectory(d, dir, src)
	if got := d.committedInline(&dir, src); !slices.Equal(want, got) {
		t.Fatal(got)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	s := &scanner{d: d, inlineDirs: map[uint64][]inlineDir{1: {dir}}}
	if _, e := s.inlineLinks(ctx, &history{hints: map[uint32][]inlineHint{15: {{}}}}, inode{num: 15}, 0, nil); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}

func FuzzInlineHistory(fz *testing.F) {
	_, _, sample := smallDirectory()
	fz.Add(append(bytes.Clone(sample[44:100]), sample[448:]...))
	fz.Add([]byte{13, 0, 0, 0, 56, 0, 2, 1, 65, 66})
	fz.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 120 {
			return
		}
		d, loc, b := smallDirectory()
		n := copy(b[44:100], data)
		copy(b[448:], data[n:])
		signDirectory(d, loc, b)
		got := d.committedInline(&loc, b)
		seen := map[string]bool{}
		for _, row := range got {
			if row.id == 0 || row.id > 64 || row.name == "" || row.name == "." || row.name == ".." || strings.ContainsAny(row.name, "/\x00") || seen[row.name] {
				t.Fatal(row)
			}
			seen[row.name] = true
		}
	})
}
