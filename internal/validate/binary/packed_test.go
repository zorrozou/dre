package binary_test

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/hex"
	"errors"
	"testing"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
	bin "github.com/zorrozou/dre/internal/validate/binary"
	"github.com/zorrozou/dre/pkg/filecheck"
)

func packedSample(codec string, empty bool) []byte {
	if codec == "zlib" {
		var b bytes.Buffer
		w := zlib.NewWriter(&b)
		if !empty {
			_, _ = w.Write(bytes.Repeat([]byte("recovery"), 250))
		}
		if err := w.Close(); err != nil {
			panic(err)
		}
		return b.Bytes()
	}
	// Python bz2.compress for 250 repetitions of "recovery" and empty input.
	src := "425a6831314159265359f60451e500027081800a00912020005060026aa193920f483241e906c83241b20d907c5dc914e14243d8114794"
	if empty {
		src = "425a683117724538509000000000"
	}
	raw, e := hex.DecodeString(src)
	if e != nil {
		panic(e)
	}
	return raw
}

func TestPackedStreams(t *testing.T) {
	ds, err := driver.Select([]string{"zlib", "bzip2"})
	if err != nil || len(ds) != 2 {
		t.Fatal(err)
	}
	for _, d := range ds {
		for _, scenario := range []string{"next", "empty", "crc", "truncated", "limit", "budget", "gap", "after", "expanded", "cancel"} {
			t.Run(d.Name+"/"+scenario, func(t *testing.T) {
				for _, width := range []int64{1, 7, 4096, 65536} {
					const at = 31
					body := packedSample(d.Name, scenario == "empty")
					data := bytes.Repeat([]byte{66}, at)
					data = append(data, body...)
					end := int64(len(data))
					data = append(data, packedSample(d.Name, false)...)
					q := c.Request{MaxExpanded: 2000, MaxRecord: 1 << 20}
					var gaps []c.Span
					var budget int64
					ctx, cancel := context.WithCancel(t.Context())
					want := "passed"
					switch scenario {
					case "crc":
						data[end-2] ^= 1
						want = "failed"
					case "limit":
						q.MaxRecord = int64(len(body)) - 1
						want = "unbounded"
					case "truncated":
						data = data[:end-1]
						want = "unbounded"
					case "budget":
						budget = int64(d.ProbeSize) + 1
					case "gap":
						gaps = []c.Span{{Offset: end - 2, Length: 1}}
						want = "unbounded"
					case "after":
						gaps = []c.Span{{Offset: end, Length: 1}}
					case "expanded":
						q.MaxExpanded--
						want = "unbounded"
					case "cancel":
						cancel()
					}
					src, e := content.NewSource(bytes.NewReader(data), "input", c.ViewDescriptor{ID: "sample", Read: c.Span{Offset: at, Length: int64(len(data)) - at}}, gaps, width, budget)
					if e != nil {
						cancel()
						t.Fatal(e)
					}
					m, e := d.Check(ctx, src, at, nil, q)
					cancel()
					if scenario == "cancel" && errors.Is(e, context.Canceled) || scenario == "budget" && errors.Is(e, c.ErrBudget) {
						continue
					}
					if scenario == "cancel" || scenario == "budget" || e != nil || len(m) != 1 || m[0].Result != want || m[0].Codec != d.Name || m[0].End > end || want == "passed" && m[0].End != end {
						t.Fatal(width, m, e, want, end)
					}
				}
			})
		}
	}
}

func TestPackedPrefilter(t *testing.T) {
	for _, h := range [][]byte{nil, {0x78, 0x9c}, {0x78, 0x5f, 2, 0, 0, 0, 0}, {0x78, 0xbb, 2, 0, 0, 0, 0}, {0x78, 1, 6, 0, 0, 0, 0}, {0x78, 1, 0, 0, 0, 0, 0}, {0x78, 1, 0xfd, 0, 0, 0, 0}} {
		if bin.ZlibHeader(h) {
			t.Fatal(h)
		}
	}
	for _, h := range []string{"BZh", "BZh01AY&SY", "BZh91AY&SZ"} {
		if bin.BzipHeader([]byte(h)) {
			t.Fatal(h)
		}
	}
	// The compressed file can also be a logical filesystem stream. The
	// unrequested prefix and suffix must not influence its member list.
	z, b := packedSample("zlib", false), packedSample("bzip2", true)
	raw := bytes.Join([][]byte{z, b, z, b}, nil)
	r, e := filecheck.Scan(t.Context(), testView(raw, int64(len(z)), 0), filecheck.Options{Formats: []string{"zlib", "bzip2"}})
	if e != nil || len(r.Records) != 3 {
		t.Fatal(r, e)
	}
	for _, item := range r.Records {
		if item.Grade != "verified" || item.Region.Offset < int64(len(z)) {
			t.Fatal(item)
		}
	}
}

func FuzzPacked(f *testing.F) {
	ds, e := driver.Select([]string{"zlib", "bzip2"})
	if e != nil {
		f.Fatal(e)
	}
	for i, d := range ds {
		for _, empty := range []bool{true, false} {
			f.Add(byte(i), packedSample(d.Name, empty), uint16(65535))
		}
	}
	f.Fuzz(func(t *testing.T, k byte, data []byte, limit uint16) {
		d := ds[k%2]
		if len(data) == 0 || len(data) > 1<<16 {
			return
		}
		q := c.Request{MaxRecord: 1 + int64(limit), MaxExpanded: 1 << 16}
		m, e := d.Check(t.Context(), testView(data, 0, 0), 0, nil, q)
		if e != nil {
			t.Fatal(e)
		}
		for _, x := range m {
			if x.End < 1 || x.End > min(q.MaxRecord, int64(len(data))) || x.Codec != d.Name {
				t.Fatal(x)
			}
		}
	})
}

func FuzzZlibPrefix(f *testing.F) {
	for _, s := range []string{"", "a", "aaaaaaaaaaaaaaaa", "abcababa", "the quick brown fox jumps over the lazy dog"} {
		f.Add([]byte(s), byte(3))
	}
	f.Fuzz(func(t *testing.T, data []byte, level byte) {
		if len(data) > 4096 {
			return
		}
		var b bytes.Buffer
		w, e := zlib.NewWriterLevel(&b, int(level%12)-2)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = w.Write(data); e != nil {
			t.Fatal(e)
		}
		if e = w.Close(); e != nil {
			t.Fatal(e)
		}
		for i := 7; i <= min(b.Len(), 25); i++ {
			if !bin.ZlibHeader(b.Bytes()[:i]) {
				t.Fatalf("length %d, prefix %x", len(data), b.Bytes()[:i])
			}
		}
	})
}
