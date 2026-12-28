package xz_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zorrozou/dre/internal/lzma"
	"github.com/zorrozou/dre/internal/xz"
)

// test/lzcodec.py writes known plaintext first, then uses independent
// encoders with varied properties and lengths.
func TestReferenceStreams(t *testing.T) {
	dir := os.Getenv("DRE_LZ_SAMPLES")
	if dir == "" {
		t.Skip("use test/lzcodec.py for independent reference streams")
	}
	cases, e := filepath.Glob(filepath.Join(dir, "*.input"))
	if e != nil || len(cases) == 0 {
		t.Fatal(e, len(cases))
	}
	var total int64
	for _, file := range cases {
		name := filepath.Base(file)
		raw, e := os.ReadFile(file)
		if e != nil {
			t.Fatal(e)
		}
		plain, e := os.ReadFile(file + ".truth")
		if e != nil {
			t.Fatal(e)
		}
		limit := int64(len(plain))
		src := bytes.NewReader(append(bytes.Clone(raw), 0, 0, 'X', 'Z'))
		var out bytes.Buffer
		var size int64
		switch {
		case strings.HasPrefix(name, "raw-"):
			size, e = lzma.Two(t.Context(), src, &out, 1<<20, limit)
		case strings.HasPrefix(name, "xz-"):
			var stream xz.Stream
			stream, e = xz.Decode(t.Context(), src, &out, limit)
			if e == nil && stream.Stored != int64(len(raw)) {
				t.Fatalf("%s stored %d", name, stream.Stored)
			}
			size = stream.Plain
		default:
			if !lzma.Possible(raw) {
				t.Fatal("prefilter discarded", name)
			}
			size, e = lzma.Alone(t.Context(), src, &out, limit)
		}
		if e != nil || !bytes.Equal(plain, out.Bytes()) || size != limit || src.Len() != 4 {
			t.Fatalf("%s error=%v consumed=%d/%d decoded=%d/%d", name, e, len(raw)+4-src.Len(), len(raw), size, limit)
		}
		total += size
	}
	t.Logf("%d independent streams verified, %d bytes", len(cases), total)
}
