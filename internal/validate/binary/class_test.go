package binary_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	bin "github.com/zorrozou/dre/internal/validate/binary"
)

func minimalClass() []byte {
	return []byte(bin.ClassMagic + "\x00\x00\x00\x3d\x00\x03" +
		"\x01\x00\x10java/lang/Object\x07\x00\x01" +
		"\x00\x21\x00\x02\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00")
}

func TestJavaTable(t *testing.T) {
	raw := minimalClass()
	data := append([]byte("before"), raw...)
	data = append(data, []byte("after")...)
	q := c.Request{MaxRecord: 1 << 19}
	v := archiveView(t, data, 1<<18)
	m, e := bin.JavaClass(t.Context(), v, 6, nil, q)
	if e != nil || len(m) != 1 || m[0].End != int64(6+len(raw)) || m[0].Result != "structured" || bin.MachHeader(raw) {
		t.Fatal(m, e)
	}
	stopped, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e = bin.JavaClass(stopped, v, 6, nil, q); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if _, e = bin.JavaClass(t.Context(), archiveView(t, raw, 10), 0, nil, q); !errors.Is(e, c.ErrBudget) {
		t.Fatal(e)
	}
	for n := 1; n < len(raw); n++ {
		m, e = bin.JavaClass(t.Context(), v, 6, nil, c.Request{MaxRecord: int64(n)})
		if e != nil || len(m) > 0 && m[0].Bounded() {
			t.Fatal(n, m, e)
		}
	}
	for _, at := range []int{0, 6, 8, 10, 11, 13, 29, 30, 31, 34, 36, 39, 41, 43, 45} {
		b := bytes.Clone(raw)
		b[at] = 0xff
		m, e = bin.JavaClass(t.Context(), archiveView(t, b, 1<<20), 0, nil, q)
		if e != nil || len(m) > 0 && m[0].Bounded() {
			t.Fatal(at, m, e)
		}
	}
}

// Use independently packaged class sizes and CRCs, never a class loader.
// Optional, local to the lab. No jar or extracted class is written out.
func TestClassFromJars(t *testing.T) {
	root := os.Getenv("DRE_CLASS_JARS")
	if root == "" || os.Getenv("DRE_REMOTE_LAB") != "1" {
		t.Skip("optional lab corpus")
	}
	jars, e := filepath.Glob(filepath.Join(root, "*.jar"))
	if e != nil || len(jars) == 0 {
		t.Fatal("empty jar directory", e)
	}
	for _, path := range jars {
		t.Run(filepath.Base(path), func(t *testing.T) {
			z, e := zip.OpenReader(path)
			if e != nil {
				t.Fatal(e)
			}
			defer z.Close()
			count := 0
			total := 0
			versions := map[uint16]int{}
			for i, f := range z.File {
				if !strings.HasSuffix(f.Name, ".class") {
					continue
				}
				if f.UncompressedSize64 > 16<<20 || f.UncompressedSize64 < 10 || total > 1<<30 {
					t.Fatal("corpus limit", i)
				}
				src, e := f.Open()
				if e != nil {
					t.Fatal(e)
				}
				raw, e := io.ReadAll(io.LimitReader(src, 1+int64(f.UncompressedSize64)))
				err := src.Close()
				if e != nil || err != nil || uint64(len(raw)) != f.UncompressedSize64 {
					t.Fatal(i, e, err)
				}
				versions[binary.BigEndian.Uint16(raw[6:])]++
				data := append([]byte("shifted"), raw...)
				data = append(data, "adjacent record"...)
				v, e := content.NewSource(bytes.NewReader(data), "jar", c.ViewDescriptor{ID: "jar", Read: c.Span{Length: int64(len(data))}}, nil, 65536, 1<<27)
				if e != nil {
					t.Fatal(e)
				}
				m, e := bin.JavaClass(t.Context(), v, 7, nil, c.Request{MaxRecord: 16 << 20})
				if e != nil || len(m) != 1 || m[0].End != int64(7+len(raw)) || m[0].Result != "structured" {
					t.Fatal(i, len(raw), m, e)
				}
				count++
				total += len(raw)
			}
			if count == 0 {
				t.Fatal("empty corpus")
			}
			t.Log("classes", count, "bytes", total, "versions", versions)
		})
	}
}

func FuzzJavaClass(f *testing.F) {
	f.Add(minimalClass()[8:], uint16(1024))
	f.Add([]byte{0, 4, 5, 0, 0}, uint16(42))
	f.Add([]byte{0, 6, 1, 0, 2, 0xc0, 0x80, 7, 0, 1, 8, 0, 1, 15, 7, 0, 2}, uint16(81))
	f.Fuzz(func(t *testing.T, raw []byte, size uint16) {
		if len(raw) > 65536 {
			return
		}
		b := append([]byte(bin.ClassMagic+"\x00\x00\x00\x41"), raw...)
		limit := int64(size) + 1
		m, e := bin.JavaClass(t.Context(), archiveView(t, b, 1<<24), 0, nil, c.Request{MaxRecord: limit})
		if e != nil || len(m) > 1 || len(m) > 0 && (m[0].End < 10 || m[0].End > min(limit, int64(len(b))) || m[0].Result == "passed") {
			t.Fatal(limit, len(b), m, e)
		}
	})
}
