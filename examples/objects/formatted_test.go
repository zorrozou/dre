package objects_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	h "github.com/zorrozou/dre/pkg/history"
)

// Deliberately limited to the two fresh layouts and three clean NILFS2
// images in test/objects.py. No general untrusted-image parser here.
var le = binary.LittleEndian

func must(t *testing.T, ok bool) {
	t.Helper()
	if !ok {
		t.Fatal("unexpected formatter output")
	}
}
func TestFormattedObjects(t *testing.T) {
	dir := os.Getenv("DRE_OBJECT_DIRECTORY")
	if dir == "" {
		t.Skip("only fresh fixtures")
	}
	must(t, filepath.IsAbs(dir) && os.Getenv("DRE_REMOTE_LAB") == "1")
	root, e := os.OpenRoot(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	for _, n := range []int{128, 256, 1024, 2048, 4096} {
		tag, size := "n", 128
		if n < 1024 {
			tag, size = "a", n
		}
		name := fmt.Sprint(tag, n)
		t.Run(name, func(t *testing.T) {
			fd, e := root.Open(name)
			if e != nil {
				t.Fatal(e)
			}
			defer fd.Close()
			st, e := fd.Stat()
			must(t, e == nil && st.Mode().IsRegular() && st.Mode().Perm()&0222 == 0 && st.Size() == int64(size)<<20)
			view, e := f.ReaderView(name, "fresh", fd, st.Size(), nil)
			must(t, e == nil)
			v, e := f.NewVolume(name, "fresh", []f.Member{{ID: "data", Role: "data", View: view, Version: "fresh", Size: st.Size()}})
			must(t, e == nil)
			if tag == "a" {
				apfs(t, v)
			} else {
				nilfs(t, v, n)
			}
		})
	}
}

func readAt(t *testing.T, v f.Volume, off, n int64) []byte {
	t.Helper()
	src, e := v.Single()
	must(t, e == nil)
	b, ok, e := f.Exact(t.Context(), src.View, off, n)
	must(t, ok && e == nil)
	return b
}
func bound(t *testing.T, v f.Volume, unit int64, head uint64, records []h.ObjectRecord) *h.ObjectMap {
	t.Helper()
	at := h.Stamp{Timeline: v.ID(), Order: 1}
	p, e := h.Select(t.Context(), h.Window{Timeline: v.ID(), Start: 1, End: 1}, at, []h.Checkpoint[uint64]{{At: at, Source: "initial", State: h.Present, Root: head}})
	must(t, e == nil)
	m, e := h.NewObjectMap(t.Context(), v, unit, p, records)
	must(t, e == nil)
	return m
}

func appleSum(b []byte) bool {
	if len(b) != 4096 {
		return false
	}
	const mod = 1<<32 - 1
	var x, y uint64
	for i := 8; i < len(b); i += 4 {
		x = (x + uint64(le.Uint32(b[i:]))) % mod
		y = (y + x) % mod
	}
	a := mod - (x+y)%mod
	return le.Uint64(b) == a|((mod-(x+a)%mod)<<32)
}

func apfs(t *testing.T, v f.Volume) {
	const bs = 4096
	nx := readAt(t, v, 0, bs)
	must(t, appleSum(nx) && string(nx[32:36]) == "NXSB" && le.Uint32(nx[36:]) == bs && le.Uint64(nx[16:]) == 1)
	container := hex.EncodeToString(nx[72:88])
	must(t, container == "4594c852b1ac4dde8b214c3d9bef6bbd")
	base := le.Uint64(nx[112:]) + uint64(le.Uint32(nx[136:]))
	must(t, base == 1 && le.Uint32(nx[140:]) == 2 && bytes.Equal(nx, readAt(t, v, int64(base+1)*bs, bs)))
	cp := readAt(t, v, int64(base)*bs, bs)
	must(t, appleSum(cp) && le.Uint64(cp[16:]) == 1 && le.Uint32(cp[24:]) == 0x4000000c && le.Uint32(cp[32:]) == 1 && le.Uint32(cp[36:]) == 4)
	var rows []h.ObjectRecord
	for i := range 4 {
		entry := cp[40+i*40:]
		must(t, le.Uint64(entry[16:]) == 0 && le.Uint32(entry[8:]) == bs)
		id := h.ObjectID{Kind: h.Ephemeral, Space: container, Number: le.Uint64(entry[24:])}
		rows = append(rows, h.ObjectRecord{Key: id, Order: 1, State: h.Present, Value: dest(le.Uint64(entry[32:]))})
	}
	m := bound(t, v, bs, base+1, rows)
	load := func(id h.ObjectID, kind, sub uint32) []byte {
		t.Helper()
		_, data, e := m.Read(t.Context(), id, func(_ context.Context, a h.Address, b []byte) error {
			if !appleSum(b) || le.Uint64(b[8:]) != a.Key.Number || le.Uint64(b[16:]) != a.Order || le.Uint32(b[24:]) != kind || le.Uint32(b[28:]) != sub {
				return f.ErrCorrupt
			}
			return nil
		})
		if e != nil || data == nil {
			t.Fatal(id, e)
		}
		return data
	}
	for i, r := range rows {
		entry := cp[40+i*40:]
		load(r.Key, le.Uint32(entry), le.Uint32(entry[4:]))
	}
	direct := func(n uint64) h.ObjectID { return h.ObjectID{Kind: h.Physical, Member: "data", Number: n, Count: 1} }
	// Fresh container and volume OMAPs are each a single fixed-width leaf.
	lookup := func(space string, omap, number uint64, typ, sub uint32) []byte {
		t.Helper()
		obj := load(direct(omap), 0x4000000b, 0)
		leaf := load(direct(le.Uint64(obj[48:])), 0x40000002, 11)
		must(t, le.Uint32(leaf[32:]) == 7 && le.Uint32(leaf[36:]) == 1 && le.Uint16(leaf[40:]) == 0)
		keyOff := 56 + int(le.Uint16(leaf[42:])) + int(le.Uint16(leaf[56:]))
		valOff := bs - 40 - int(le.Uint16(leaf[58:]))
		must(t, keyOff+16 <= valOff && valOff+16 <= bs-40)
		key, val := leaf[keyOff:], leaf[valOff:]
		must(t, le.Uint64(key) == number && le.Uint64(key[8:]) == 1 && le.Uint32(val) == 0 && le.Uint32(val[4:]) == bs)
		id := h.ObjectID{Space: space, Kind: h.Virtual, Number: number}
		rows = append(rows, h.ObjectRecord{Key: id, Order: le.Uint64(key[8:]), State: h.Present, Value: dest(le.Uint64(val[8:]))})
		m = bound(t, v, bs, base+1, rows)
		out := load(id, typ, sub)
		other := id
		other.Space = "unrelated"
		a, e := m.Resolve(t.Context(), other)
		must(t, e == nil && a.State == h.Absent)
		return out
	}
	volume := lookup(container, le.Uint64(nx[160:]), le.Uint64(nx[184:]), 13, 0)
	uuid := hex.EncodeToString(volume[240:256])
	must(t, string(volume[32:36]) == "APSB" && uuid == "a1ad17269ee543ad87f2ab7d0190390d" && bytes.Contains(volume, []byte("Golden")))
	root := lookup(uuid, le.Uint64(volume[128:]), le.Uint64(volume[136:]), 2, 14)
	must(t, le.Uint16(root[32:])&3 == 3 && le.Uint32(root[36:]) > 0)
	root[100] ^= 1
	must(t, !appleSum(root))
	t.Log("COW APFS: 4 checkpoint entries, 4 physical map pages, 2 virtual targets checked")
}

func nilfs(t *testing.T, v f.Volume, unit int) {
	bs := int64(unit)
	sb := readAt(t, v, 1024, 280)
	seed := le.Uint32(sb[12:])
	crc := func(data []byte) uint32 { return ^crc32.Update(^seed, crc32.IEEETable, data) }
	sum := le.Uint32(sb[16:])
	clear(sb[16:20])
	must(t, crc(sb) == sum && le.Uint16(sb[6:]) == 0x3434 && le.Uint16(sb[8:]) == 280 && 1024<<le.Uint32(sb[20:]) == unit && le.Uint16(sb[146:]) == 32)
	base := le.Uint64(sb[64:])
	must(t, le.Uint64(sb[56:]) == 1 && base == 4096/uint64(bs))
	head := readAt(t, v, 4096, bs)
	count := int(le.Uint32(head[40:]))
	must(t, (count == 11 || count == 12) && le.Uint32(head[8:]) == 0x1eaffa11 && le.Uint64(head[56:]) == 1 && le.Uint16(head[14:]) == 7)
	segment := readAt(t, v, 4096, bs*int64(count))
	sr := segment[(count-1)*unit:]
	must(t, crc(segment[4:]) == le.Uint32(head) && le.Uint16(sr[4:]) == 400 && crc(sr[4:400]) == le.Uint32(sr))
	block := func(n uint64) []byte {
		t.Helper()
		must(t, n >= base && n-base < uint64(count))
		off := int(n-base) * unit
		return segment[off : off+unit]
	}
	bitmap, table := block(le.Uint64(sr[88:])), block(le.Uint64(sr[96:]))
	space := hex.EncodeToString(sb[152:168])
	id := func(n uint64) h.ObjectID { return h.ObjectID{Kind: h.Virtual, Space: space, Number: n} }
	var rows []h.ObjectRecord
	for i := 1; i < unit/32; i++ {
		if bitmap[i/8]&(1<<(i%8)) == 0 {
			continue
		}
		r := table[32*i:]
		d := dest(le.Uint64(r))
		d.Until = le.Uint64(r[16:])
		rows = append(rows, h.ObjectRecord{Key: id(uint64(i)), Order: le.Uint64(r[8:]), State: h.Present, Value: d})
	}
	must(t, len(rows) == count-5)
	m := bound(t, v, bs, base+uint64(count-1), rows)
	load := func(n uint64) []byte {
		t.Helper()
		a, b, e := m.Read(t.Context(), id(n), func(_ context.Context, a h.Address, b []byte) error {
			if !bytes.Equal(b, block(a.Value.Block)) || a.Value.Block != base+n {
				return f.ErrCorrupt
			}
			return nil
		})
		must(t, e == nil && a.State == h.Present && len(b) == unit)
		return b
	}
	for _, r := range rows {
		load(r.Key.Number)
	}
	// super-root -> checkpoint file -> inode file -> root directory.
	cp := load(le.Uint64(sr[208:]))
	must(t, le.Uint64(cp[216:]) == 1)
	inodes := load(le.Uint64(cp[336:]))
	dir := load(le.Uint64(inodes[320:]))
	must(t, le.Uint64(dir) == 2 && dir[12] == '.' && le.Uint64(dir[16:]) == 2 && string(dir[28:30]) == "..")
	t.Logf("COW NILFS2: %d mapped blocks of %d bytes and root directory checked", len(rows), unit)
}
