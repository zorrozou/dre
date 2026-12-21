package pointers_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	h "github.com/zorrozou/dre/pkg/history"
)

// Adapter for the specific small non-encrypted OpenZFS test fixtures.
// zdb independently supplies version, member IDs, TXG, slot and root DVAs.
// No pool import. This is not an arbitrary vdev or filesystem parser.
type label struct {
	Name                       string
	Pool, Top, Member, Version uint64
	Root                       struct {
		Index, Tx uint64
		Locations []uint64
		Check     [4]uint64
	}
}

const diskSize = 64 << 20

type fault struct {
	io.ReaderAt
	at int64
}

func (r fault) ReadAt(b []byte, off int64) (int, error) {
	n, e := r.ReaderAt.ReadAt(b, off)
	if off <= r.at && r.at < off+int64(n) {
		b[r.at-off] ^= 1
	}
	return n, e
}

func members(t *testing.T, dir *os.Root, set []label, bad int64, failAll bool) f.Volume {
	t.Helper()
	var mm []f.Member
	for i, label := range set {
		fd, e := dir.Open(label.Name)
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { fd.Close() })
		st, e := fd.Stat()
		guard(t, e == nil && st.Mode().IsRegular() && st.Mode().Perm()&0222 == 0 && st.Size() == diskSize)
		var raw io.ReaderAt = fd
		if bad >= 0 && (i == 0 || failAll) {
			raw = fault{fd, bad}
		}
		id, version := fmt.Sprint(label.Member), fmt.Sprint(label.Root.Tx)
		view, e := f.ReaderView(id, version, raw, diskSize, nil)
		guard(t, e == nil)
		if failAll {
			view = nil
		}
		mm = append(mm, f.Member{ID: id, Role: "vdev", Version: version, Size: diskSize, View: view})
	}
	vol, e := f.NewVolume(fmt.Sprint(set[0].Pool), fmt.Sprint(set[0].Root.Tx), mm)
	guard(t, e == nil)
	return vol
}

func rootPointer(t *testing.T, v f.Volume, ref label) (h.Pin[[128]byte], binary.ByteOrder) {
	t.Helper()
	var checks []h.Checkpoint[[128]byte]
	at := h.Stamp{Timeline: v.ID(), Order: ref.Root.Tx}
	var order binary.ByteOrder
	guard(t, ref.Root.Index < 128)
	for _, member := range v.Members() {
		for _, start := range []int64{0, 256 << 10, diskSize - 512<<10, diskSize - 256<<10} {
			off := start + (128 << 10) + int64(ref.Root.Index)*1024
			data, ok, e := f.Exact(t.Context(), member.View, off, 1024)
			guard(t, e == nil && ok)
			var u binary.ByteOrder = binary.BigEndian
			if binary.LittleEndian.Uint64(data) == 0xbab10c {
				u = binary.LittleEndian
			}
			guard(t, order == nil || order == u)
			order = u
			guard(t, u.Uint64(data) == 0xbab10c && u.Uint64(data[8:]) == ref.Version && u.Uint64(data[16:]) == ref.Root.Tx)
			guard(t, u.Uint64(data[984:]) == 0x210da7ab10c7a11)
			saved := [32]byte(data[992:])
			clear(data[992:])
			u.PutUint64(data[992:], uint64(off))
			expected := sha256.Sum256(data)
			for i := range 4 {
				guard(t, u.Uint64(saved[i*8:]) == binary.BigEndian.Uint64(expected[8*i:]))
			}
			checks = append(checks, h.Checkpoint[[128]byte]{At: at, Root: [128]byte(data[40:]), Source: fmt.Sprint(member.ID, "/", off), State: h.Present})
		}
	}
	pin, e := h.Select(t.Context(), h.Window{Timeline: v.ID(), End: at.Order}, at, checks)
	guard(t, e == nil && pin.State() == h.Present && len(pin.Sources()) == 4*len(v.Members()))
	return pin, order
}

func fletcher(b []byte, u binary.ByteOrder) [4]uint64 {
	var a, c, d, e uint64
	for len(b) >= 4 {
		a += uint64(u.Uint32(b))
		c += a
		d += c
		e += d
		b = b[4:]
	}
	return [4]uint64{a, c, d, e}
}

func block(t *testing.T, v f.Volume, pin h.Pin[[128]byte], u binary.ByteOrder, raw []byte, ref label, typ uint64, upper uint64) (*h.Pointer, int64, bool, binary.ByteOrder) {
	t.Helper()
	guard(t, len(raw) >= 128)
	var words [16]uint64
	for i := range words {
		words[i] = u.Uint64(raw[8*i:])
	}
	prop, born := words[6], words[10]
	// The target can have a different byte order than the pointer itself.
	var target binary.ByteOrder = binary.BigEndian
	if prop>>63 == 1 {
		target = binary.LittleEndian
	}
	codec := (prop >> 32) & 255
	guard(t, prop>>40&255 == 7 && prop>>48&255 == typ && prop>>56&127 == 0 && (codec == 2 || codec == 3))
	guard(t, born > 0 && born <= upper && words[9] == 0)
	stored, plain := int64((prop>>16&65535)+1)*512, int64((prop&65535)+1)*512
	guard(t, stored <= plain && plain <= 16384 && (codec != 2 || plain == stored))
	ck := [4]uint64(words[12:])
	at := pin.Stamp()
	at.Order = born
	check := func(ctx context.Context, b []byte) (string, error) {
		if fletcher(b, target) != ck {
			return "fletcher4", nil
		}
		return "", ctx.Err()
	}
	p := &h.Pointer{ID: "top", Span: f.Span{Length: stored}, Birth: at, Check: check}
	for i := range 3 {
		n, w := words[2*i], words[2*i+1]
		if n == 0 {
			guard(t, w == 0)
			continue
		}
		guard(t, n == uint64(stored/512) && w < diskSize/512 && i == len(p.Routes))
		if typ == 11 {
			guard(t, i < len(ref.Root.Locations) && w*512 == ref.Root.Locations[i] && ck == ref.Root.Check)
		}
		leaf := &h.Pointer{ID: fmt.Sprint("dva-", i), Span: p.Span, Birth: at, Check: check}
		for _, m := range v.Members() {
			leaf.Copies = append(leaf.Copies, f.Run{Span: p.Span, Member: m.ID, Physical: 4<<20 + int64(w)*512, State: f.Data})
		}
		p.Routes = append(p.Routes, []*h.Pointer{leaf})
	}
	guard(t, len(p.Routes) > 0 && (typ != 11 || len(p.Routes) == len(ref.Root.Locations)))
	return p, plain, codec == 3, target
}

func TestZpool(t *testing.T) {
	path := os.Getenv("DRE_ZPOOL_DIRECTORY")
	if path == "" {
		t.Skip("optional OpenZFS lab fixtures")
	}
	guard(t, filepath.IsAbs(path) && os.Getenv("DRE_REMOTE_LAB") == "1")
	dir, e := os.OpenRoot(path)
	if e != nil {
		t.Fatal(e)
	}
	defer dir.Close()
	manifest, e := dir.ReadFile("groups")
	guard(t, e == nil)
	var sets [][]label
	e = json.Unmarshal(manifest, &sets)
	guard(t, e == nil && len(sets) == 18)
	var copies, compressed, damaged, found, unavailable, swaps int
	for _, set := range sets {
		ref := set[0]
		t.Run(ref.Name, func(t *testing.T) {
			vol := members(t, dir, set, -1, false)
			pin, u := rootPointer(t, vol, ref)
			raw, ok := pin.Root()
			guard(t, ok)
			bp := raw[:]
			upper := pin.Stamp().Order
			for _, typ := range []uint64{11, 10, 1} {
				p, length, packed, next := block(t, vol, pin, u, bp, ref, typ, upper)
				if next != u {
					swaps++
				}
				u = next
				upper = p.Birth.Order
				good, e := h.ReadPointer(t.Context(), vol, pin, p)
				if e != nil || good.Proof.Choice != 0 || len(good.Runs) != 1 {
					t.Fatal(typ, good.Proof, e)
				}
				for _, a := range good.Proof.Routes {
					guard(t, a.State == h.Present && len(a.Parts) == 1 && len(a.Parts[0].Copies) == len(set))
					for _, one := range a.Parts[0].Copies {
						guard(t, one.Verdict == f.ReplicaChecked)
						copies++
					}
				}
				faulty := members(t, dir, set, good.Runs[0].Physical, false)
				alt, e := h.ReadPointer(t.Context(), faulty, pin, p)
				guard(t, e == nil && alt.Proof.Routes[0].Parts[0].Copies[0].Verdict == f.ReplicaRejected)
				damaged++
				if len(p.Routes)*len(set) == 1 {
					guard(t, alt.Proof.State == h.Unavailable && alt.Bytes == nil)
					unavailable++
				} else {
					guard(t, alt.Proof.State == h.Present && len(alt.Runs) == 1 && alt.Runs[0] != good.Runs[0] && bytes.Equal(alt.Bytes, good.Bytes))
					found++
				}
				missing := members(t, dir, set, -1, true)
				none, e := h.ReadPointer(t.Context(), missing, pin, p)
				guard(t, e == nil && none.Proof.State == h.Unavailable && none.Bytes == nil && len(none.Runs) == 0)
				data := good.Bytes
				if packed {
					compressed++
					m := good.Runs[0]
					pages, e := f.NewPageReader(vol, f.PageLimits{Units: 1, Expansion: length, Retain: 0})
					guard(t, e == nil)
					unit := f.Unit{Codec: "lzjb", Inputs: []f.EncodedRange{{Member: m.Member, Physical: m.Physical, Length: m.Length}}, DecodedSize: length, Align: 512}
					page, e := pages.Open(t.Context(), "meta", unit, false)
					if e != nil {
						t.Fatal(typ, unit, e)
					}
					data, ok, e = f.Exact(t.Context(), page, 0, length)
					guard(t, ok && e == nil)
				}
				switch typ {
				case 11:
					guard(t, len(data) >= 1024 && data[0] == 10 && data[2] == 1)
					bp = data[64:192]
				case 10:
					guard(t, len(data) == 16384 && data[512] == 1 && data[514] == 1)
					bp = data[576:704]
				case 1:
					guard(t, len(data) == 512 && u.Uint64(data) == 0x8000000000000003 && bytes.Contains(data, []byte("root_dataset")))
				}
			}
		})
	}
	guard(t, damaged == 54 && found+unavailable == damaged && swaps == 2)
	t.Logf("BP copies=%d compressed=%d damaged=%d alternate=%d withheld=%d byte-order-changes=%d", copies, compressed, damaged, found, unavailable, swaps)
}
