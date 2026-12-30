package filecheck_test

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
	"math/rand"
	"testing"

	"github.com/zorrozou/dre/pkg/filecheck"
)

func ExampleDecodeZIPEntry() {
	// Build an independent sequential record for the example. In a recovery
	// job these bytes come from one complete zip-entry receipt.
	var archive bytes.Buffer
	w := zip.NewWriter(&archive)
	member, err := w.Create("../draft.txt")
	if err != nil {
		panic(err)
	}
	if _, err = member.Write([]byte("draft")); err != nil {
		panic(err)
	}
	if err = w.Close(); err != nil {
		panic(err)
	}
	b := archive.Bytes()
	raw := b[:binary.LittleEndian.Uint32(b[len(b)-6:])]
	// Save the expected digest separately from the input under test.
	expected := sha256.Sum256(raw)
	received := bytes.Clone(raw)
	if sha256.Sum256(received) != expected {
		panic("receipt mismatch")
	}
	data, err := filecheck.DecodeZIPEntry(context.Background(), received, 4096)
	if err != nil {
		panic(err)
	}
	fmt.Println(len(data), string(data))
	// Output: 5 draft
}

func TestZIPDecodeExamples(t *testing.T) {
	r := rand.New(rand.NewSource(884))
	cases := 0
	total := 0
	for _, n := range []int{1, 3, 127, 128, 129, 1023, 1024, 1025, 8191, 8192, 8193, 32767, 32768, 32769, 65535, 1 << 20} {
		for _, random := range []bool{false, true} {
			data := make([]byte, n)
			if random {
				_, _ = r.Read(data)
			}
			var archive bytes.Buffer
			w := zip.NewWriter(&archive)
			out, e := w.Create("recovered/draft")
			if e != nil {
				t.Fatal(e)
			}
			if _, e = out.Write(data); e != nil {
				t.Fatal(e)
			}
			if e = w.Close(); e != nil {
				t.Fatal(e)
			}
			b := archive.Bytes()
			dir := binary.LittleEndian.Uint32(b[len(b)-6:])
			if string(b[dir:dir+4]) != "PK\x01\x02" {
				t.Fatal("central directory")
			}
			v, e := zip.NewReader(bytes.NewReader(b), int64(len(b)))
			if e != nil || len(v.File) != 1 {
				t.Fatal(e)
			}
			member, e := v.File[0].Open()
			if e != nil {
				t.Fatal(e)
			}
			expected, e := io.ReadAll(member)
			if e != nil || member.Close() != nil || !bytes.Equal(expected, data) {
				t.Fatal(e)
			}
			// The decoder receives only the local record. Cross-check the entire
			// output, including zeros and randomized high-entropy blocks.
			got, e := filecheck.DecodeZIPEntry(t.Context(), b[:dir], int64(n))
			if e != nil || !bytes.Equal(got, expected) {
				t.Fatal(n, e)
			}
			for _, bad := range [][]byte{b, b[:dir-1], b[:dir+1]} {
				if got, e = filecheck.DecodeZIPEntry(t.Context(), bad, int64(n)); e == nil || got != nil {
					t.Fatal(n, e)
				}
			}
			cases++
			total += n
		}
	}
	fmt.Println("FC03g content", cases, total, 3*cases)
}
