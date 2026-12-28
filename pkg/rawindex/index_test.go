package rawindex_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/zorrozou/dre/pkg/dre"
	"github.com/zorrozou/dre/pkg/rawindex"
)

type pack struct{ data, idx, regions, parts string }

func (p pack) readers() rawindex.Files {
	f := rawindex.Files{Data: strings.NewReader(p.data), Index: strings.NewReader(p.idx), Map: strings.NewReader(p.regions)}
	if p.parts != "" {
		f.Partial = strings.NewReader(p.parts)
	}
	return f
}
func (p pack) report(s dre.RawSummary) dre.RawReport {
	r := dre.RawReport{RawSummary: s}
	r.IndexBytes = int64(len(p.idx))
	r.MapBytes = int64(len(p.regions))
	add := func(id, suffix, body string) {
		r.Receipts = append(r.Receipts, dre.Receipt{File: "RAW_FRAGMENTS." + suffix, CandidateID: "raw-" + id, Logical: dre.Span{Length: int64(len(body))}, Verified: true, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(body)))})
	}
	add("data", "bin", p.data)
	add("index", "idx", p.idx)
	if p.parts != "" {
		add("parts", "part", p.parts)
	}
	add("map", "map", p.regions)
	return r
}

func TestRawConsumer(t *testing.T) {
	root, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	src, out, work := filepath.Join(root, "input"), filepath.Join(root, "out"), filepath.Join(root, "work")
	if e = os.Mkdir(out, 0700); e != nil {
		t.Fatal(e)
	}
	if e = os.Mkdir(work, 0700); e != nil {
		t.Fatal(e)
	}
	data := bytes.Repeat([]byte{0x43}, 13317)
	clear(data[2048:6144])
	if e = os.WriteFile(src, data, 0400); e != nil {
		t.Fatal(e)
	}
	for _, allow := range []bool{false, true} {
		source := dre.Span{Offset: 13, Length: 13248}
		req := dre.Request{Source: src, Work: work, Output: out, Read: source, RawBlockSize: 1024, AllowPartial: allow, Window: 43, Gaps: []dre.Span{{Offset: 1101, Length: 218}, {Offset: 1319, Length: 9}, {Offset: 8034, Length: 3017}}}
		spec, e := dre.Plan(req)
		if e != nil {
			t.Fatal(e)
		}
		r, e := dre.Run(t.Context(), spec, dre.Grant{PlanID: spec.ID})
		if e != nil {
			t.Fatal(e)
		}
		folder := filepath.Join(out, "job-"+spec.ID)
		body := func(suffix string) string {
			p, err := os.ReadFile(filepath.Join(folder, "RAW_FRAGMENTS."+suffix))
			if err != nil {
				t.Fatal(err)
			}
			return string(p)
		}
		b := pack{data: body("bin"), idx: body("idx"), regions: body("map")}
		if allow {
			b.parts = body("part")
		}
		if _, e = rawindex.Inspect(t.Context(), *r.RawFragments, b.readers()); e != nil {
			t.Fatal(e, b.regions)
		}
		blocks, e := rawindex.Inspect(t.Context(), *r.RawFragments, b.readers(), 12, 11, 10, 9, 8, 7, 6, 5, 4, 3, 2, 1, 0)
		if e != nil || len(blocks) != 13 {
			t.Fatal(e, blocks)
		}
		pos := int64(13)
		for i, bk := range blocks {
			if int64(i) != bk.Number {
				t.Fatal(bk)
			}
			for _, x := range bk.Segments {
				if x.Source != pos || x.Length <= 0 || x.Source/1024 != bk.Number || (x.Source+x.Length-1)/1024 != bk.Number {
					t.Fatal(x)
				}
				end := pos + x.Length
				lost := pos >= 1101 && end <= 1328 || pos >= 8034 && end <= 11051
				switch x.State {
				case rawindex.Data, rawindex.Partial:
					if x.State == rawindex.Partial && !allow || lost {
						t.Fatal(x)
					}
					want := b.data
					file := "RAW_FRAGMENTS.bin"
					if x.State == rawindex.Partial {
						want = b.parts
						file = "RAW_FRAGMENTS.part"
					}
					if x.File != file || want[x.Offset:x.Offset+x.Length] != string(data[pos:end]) {
						t.Fatal(x)
					}
				case rawindex.Zero:
					if lost || !bytes.Equal(data[pos:end], make([]byte, x.Length)) {
						t.Fatal(x)
					}
				case rawindex.Missing:
					if !lost {
						t.Fatal(x)
					}
				case rawindex.Withheld:
					if allow || lost {
						t.Fatal(x)
					}
				default:
					t.Fatal(x)
				}
				pos = end
			}
		}
		if pos != source.End() {
			t.Fatal(pos)
		}
		for _, patch := range []func(*pack){
			func(q *pack) { q.data = q.data[1:] }, func(q *pack) { q.idx += "0 1\n" }, func(q *pack) { q.regions += "\n" },
			func(q *pack) { q.regions = strings.Replace(q.regions, "gap", "part", 1) }, func(q *pack) { q.parts += "!" },
		} {
			x := b
			patch(&x)
			if got, e := rawindex.Inspect(t.Context(), *r.RawFragments, x.readers(), 0); !errors.Is(e, rawindex.ErrDelivery) || got != nil {
				t.Fatal(e, got)
			}
		}
		for _, n := range [][]int64{{-1}, {0, 0}, {13}, {math.MaxInt64}} {
			if _, e := rawindex.Inspect(t.Context(), *r.RawFragments, b.readers(), n...); !errors.Is(e, rawindex.ErrSelection) {
				t.Fatal(n, e)
			}
		}
		if _, e := rawindex.Inspect(t.Context(), *r.RawFragments, b.readers(), make([]int64, rawindex.MaxBlocks+1)...); !errors.Is(e, rawindex.ErrLimit) {
			t.Fatal(e)
		}
		stop, cancel := context.WithCancel(t.Context())
		cancel()
		if _, e = rawindex.Inspect(stop, *r.RawFragments, b.readers()); !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
	}
}

func TestRecomputedReceipts(t *testing.T) {
	s := dre.RawSummary{ViewID: "v", Region: dre.Span{Offset: 510, Length: 7}, BlockSize: 512, Blocks: 2, Stored: 2, DataBytes: 7}
	original := pack{data: "ab12345", idx: "0 0\n1 2\n", regions: "data 510 7 0\n"}
	sample := func(p pack) error {
		_, e := rawindex.Inspect(t.Context(), p.report(s), p.readers(), 0, 1)
		return e
	}
	if e := sample(original); e != nil {
		t.Fatal(e)
	}
	for _, line := range []string{"data 510 2 0\ndata 512 5 2\n", "data 510 7 1\n", "data 510 6 0\n", "data 510 7 0", "zero 510 7 -1\n", "part 510 7 0\n", "unknown 510 7 0\n", "data 510 07 0\n", "data 510 9223372036854775807 0\n"} {
		p := original
		p.regions = line
		if e := sample(p); !errors.Is(e, rawindex.ErrDelivery) {
			t.Fatal(line, e)
		}
	}
	for _, idx := range []string{"0 0\n1 0\n", "1 0\n0 2\n", "0 0\n0 2\n", "0 0\n", strings.Repeat("0", 70000) + " 0\n1 2\n"} {
		p := original
		p.idx = idx
		if e := sample(p); !errors.Is(e, rawindex.ErrDelivery) {
			t.Fatal(len(idx), e)
		}
	}
	p := original
	p.data = "\x00\x0012345"
	if e := sample(p); !errors.Is(e, rawindex.ErrDelivery) {
		t.Fatal(e)
	}
}

func TestHugeZeroMap(t *testing.T) {
	const n = int64(math.MaxInt64)
	const blocks = (n-1)/512 + 1
	s := dre.RawSummary{ViewID: "v", Region: dre.Span{Length: n}, BlockSize: 512, Blocks: blocks, Zero: blocks, ZeroBytes: n}
	p := pack{regions: "zero 0 " + strconv.FormatInt(n, 10) + " -1\n"}
	got, e := rawindex.Inspect(t.Context(), p.report(s), p.readers(), blocks-1, 0, 1)
	if e != nil || len(got) != 3 || !reflect.DeepEqual(got[2].Segments, []rawindex.Segment{{State: rawindex.Zero, Source: n - 511, Length: 511, Offset: -1}}) {
		t.Fatal(e, got)
	}
}

func FuzzBlockMap(f *testing.F) {
	f.Add("data 510 7 0\n", "0 0\n1 2\n", "abcdefg")
	f.Add("gap 510 1 -1\npart 511 6 0\n", "", "")
	f.Fuzz(func(t *testing.T, mapping, index, body string) {
		if len(mapping)+len(index)+len(body) > 65536 {
			return
		}
		s := dre.RawSummary{ViewID: "v", Region: dre.Span{Offset: 510, Length: 7}, BlockSize: 512, Blocks: 2, Stored: 2, DataBytes: 7}
		p := pack{data: body, idx: index, regions: mapping}
		got, e := rawindex.Inspect(t.Context(), p.report(s), p.readers(), 0, 1)
		if e == nil && (mapping != "data 510 7 0\n" || index != "0 0\n1 2\n" || len(body) != 7 || len(got) != 2) {
			t.Fatal(got)
		}
		if e != nil && got != nil {
			t.Fatal("partial result")
		}
	})
}
