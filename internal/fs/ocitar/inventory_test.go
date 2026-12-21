package ocitar

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"strings"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func archiveMember(t *testing.T, p []byte) f.Member {
	t.Helper()
	v, e := f.ReaderView("archive", "1", bytes.NewReader(p), int64(len(p)), nil)
	if e != nil {
		t.Fatal(e)
	}
	return f.Member{ID: "layer", Role: "oci-tar", Version: "1", Size: int64(len(p)), View: v}
}
func bytesOf(t testing.TB, rows ...tar.Header) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := tar.NewWriter(&buf)
	for _, h := range rows {
		if err := w.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if h.Size > 0 {
			if _, e := w.Write(bytes.Repeat([]byte{0xab}, int(h.Size))); e != nil {
				t.Fatal(e)
			}
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
func TestArchiveBoundaries(t *testing.T) {
	ctx := t.Context()
	p := bytesOf(t, tar.Header{Name: "long/name", Size: 513})
	sum := sha256.Sum256(p)
	id := "sha256:" + hex.EncodeToString(sum[:])
	if !ValidDiffID(id) || ValidDiffID(strings.ToUpper(id)) || ValidDiffID("sha256:xyz") || ValidDiffID("sha256:"+strings.Repeat("z", 64)) {
		t.Fatal("DiffID validation")
	}
	lay, files, e := Inventory(ctx, archiveMember(t, p), "img", id)
	if e != nil || len(lay.Entries) != 2 || len(files) != 1 {
		t.Fatal(lay, e)
	}
	for k, x := range files {
		if k.Volume != id || x.Runs[0].Physical != 512 || x.Runs[0].Length != 513 {
			t.Fatal(k, x)
		}
	}
	tail := append(append([]byte(nil), p...), make([]byte, 512)...)
	tail[len(tail)-1] = 5
	for _, raw := range [][]byte{p[:511], p[:512], p[:1024], p[:len(p)-512], tail, append(p, p...)} {
		if _, _, e := Inventory(ctx, archiveMember(t, raw), "img", ""); e == nil {
			t.Fatal("truncated or concatenated layer accepted", len(raw))
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, e := Inventory(ctx, archiveMember(t, p), "img", ""); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if _, e := align(math.MaxInt64); e == nil {
		t.Fatal("alignment overflow")
	}
}
func TestChainUsesArchiveIdentity(t *testing.T) {
	p := bytesOf(t, tar.Header{Name: "one", Typeflag: tar.TypeLink, Linkname: "two"},
		tar.Header{Name: "two", Typeflag: tar.TypeLink, Linkname: "three"}, tar.Header{Name: "three", Size: 2})
	for range 12 {
		l, files, e := Inventory(t.Context(), archiveMember(t, p), "img", "")
		if e != nil || len(l.Entries) != 3 || len(files) != 1 {
			t.Fatal(l, e)
		}
		if l.Entries[0].Key != l.Entries[1].Key || l.Entries[1].Key != l.Entries[2].Key {
			t.Fatal(l)
		}
	}
}

func FuzzArchive(fz *testing.F) {
	fz.Add(bytesOf(fz, tar.Header{Name: "d/x", Size: 23}))
	fz.Add(make([]byte, 1024))
	fz.Add([]byte("not a header"))
	fz.Fuzz(func(t *testing.T, p []byte) {
		if len(p) == 0 || len(p) > 256<<10 {
			return
		}
		m := archiveMember(t, p)
		_, files, e := Inventory(t.Context(), m, "a", "")
		if e != nil {
			return
		}
		for _, o := range files {
			for _, r := range o.Runs {
				if r.Member != m.ID || r.Physical < 0 || r.Physical > m.Size-r.Length || r.Length < 1 {
					t.Fatal("invalid extent")
				}
			}
		}
	})
}
