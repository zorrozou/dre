package xfs

import (
	"bytes"
	"context"
	"errors"
	"hash/crc32"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

const toyStride = 32 * 1024

func checksumSector(b []byte, at int) {
	clear(b[at : at+4])
	le.PutUint32(b[at:], crc32.Checksum(b, table))
}

func secondaries() []byte {
	x := make([]byte, 4*toyStride)
	for i := 1; i < 4; i++ {
		h := x[i*toyStride : i*toyStride+512]
		copy(h, "XFSB")
		be.PutUint32(h[4:], 1024)
		be.PutUint64(h[8:], 128)
		h[32] = 0x37
		be.PutUint64(h[48:], 70)
		be.PutUint64(h[56:], 16)
		be.PutUint32(h[84:], 32)
		be.PutUint32(h[88:], 4)
		be.PutUint32(h[96:], 10)
		be.PutUint16(h[100:], 0x2405)
		be.PutUint16(h[102:], 512)
		be.PutUint16(h[104:], 512)
		be.PutUint16(h[106:], 2)
		h[120], h[121], h[122], h[123], h[124] = 10, 9, 9, 1, 5
		checksumSector(h, 224)
		for j, t := range []struct {
			magic       string
			uuid, check int
		}{{"XAGF", 64, 216}, {"XAGI", 296, 312}} {
			at := i*toyStride + (j+1)*512
			p := x[at : at+512]
			copy(p, t.magic)
			be.PutUint32(p[4:], 1)
			be.PutUint32(p[8:], uint32(i))
			be.PutUint32(p[12:], 32)
			p[t.uuid] = 0x37
			checksumSector(p, t.check)
		}
	}
	return x
}

type countSurvey struct {
	*bytes.Reader
	size int
}

func (r *countSurvey) ReadAt(b []byte, at int64) (int, error) {
	n, e := r.Reader.ReadAt(b, at)
	r.size += n
	return n, e
}

func testGroups(t *testing.T, x []byte, gaps ...f.Span) (f.Volume, *countSurvey) {
	t.Helper()
	r := &countSurvey{Reader: bytes.NewReader(x)}
	size := int64(len(x))
	view, e := f.ReaderView("data", "v", r, size, gaps)
	if e != nil {
		t.Fatal(e)
	}
	v, e := f.NewVolume("sample", "v", []f.Member{{ID: "data", Role: "data", Version: "v", Size: size, View: view}})
	if e != nil {
		t.Fatal(e)
	}
	return v, r
}

func TestSurvivingDiscovery(t *testing.T) {
	x := secondaries()
	v, r := testGroups(t, x)
	ctx := t.Context()
	driver, e := (Driver{}).SelectMethods([]string{"surviving-groups"})
	if e != nil {
		t.Fatal(e)
	}
	d := driver.(f.PreparedDriver)
	p, start, e := d.Prepare(ctx, v)
	if e != nil || !p.Matched || p.Unsupported != "" || start == nil || r.size < len(x) {
		t.Fatal(e, p, r.size)
	}
	first := r.size
	r.size = 0
	s, e := start(ctx)
	if e != nil || s == nil || r.size >= len(x)/2 {
		t.Fatal(e, r.size)
	}
	warm := r.size
	r.size = 0
	s, e = d.Open(ctx, v, p)
	if e != nil || s == nil || r.size < len(x) {
		t.Fatal(e, r.size)
	}
	t.Log("survey, immediately following open, reopened bytes", first, warm, r.size)
	// Changing a supporting AG after preparation invalidates that open.
	_, again, e := d.Prepare(ctx, v)
	if e != nil || again == nil {
		t.Fatal(e)
	}
	x[3*toyStride+514] ^= 1
	if _, e = again(ctx); !errors.Is(e, f.ErrCorrupt) {
		t.Fatal(e)
	}
	if _, e = d.Open(ctx, v, p); !errors.Is(e, f.ErrCorrupt) {
		t.Fatal(e)
	}
	if _, e = f.SurveyBackups(ctx, Driver{}, v, 1); !errors.Is(e, f.ErrBudget) {
		t.Fatal(e)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, e = d.Prepare(canceled, v); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if _, e = start(canceled); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}

func TestSurvivingPositions(t *testing.T) {
	ctx := t.Context()
	x := secondaries()
	for _, at := range []int{224, 512 + 216, 1024 + 312} {
		for i := 1; i <= 3; i++ {
			v, _ := testGroups(t, x, f.Span{Offset: int64(i*toyStride + at), Length: 1})
			rows, e := f.SurveyBackups(ctx, Driver{}, v, 4)
			if e != nil || len(rows) != 1 || len(rows[0].Copies) != 2 {
				t.Fatal(e, rows)
			}
			for _, c := range rows[0].Copies {
				if c.Slot == uint64(i) {
					t.Fatal(i, c)
				}
			}
		}
	}
	// Attribute use is mutable; a sector-size or directory change is not.
	h := bytes.Clone(x[toyStride : toyStride+512])
	other := bytes.Clone(h)
	other[101] ^= 0x10
	if !bytes.Equal(groupLayout(h), groupLayout(other)) {
		t.Fatal("attribute flag")
	}
	other[192] ^= 1
	if bytes.Equal(groupLayout(h), groupLayout(other)) {
		t.Fatal("directory blocks")
	}
}

// Mutate each of the three sectors, sometimes repairing the local CRC.
// A syntactically valid page still has to match the other two and its slot.
func FuzzGroupPair(fz *testing.F) {
	fz.Add(uint16(0), []byte("XFSB"), true)
	fz.Add(uint16(512+11), []byte{2}, true)
	fz.Add(uint16(1024+296), []byte{1, 2}, false)
	original := secondaries()
	fz.Fuzz(func(t *testing.T, index uint16, payload []byte, seal bool) {
		if len(payload) > 1536 {
			return
		}
		raw := bytes.Clone(original[toyStride : toyStride+1536])
		copy(raw[int(index)%len(raw):], payload)
		if seal {
			for i, k := range []int{224, 216, 312} {
				checksumSector(raw[i*512:(i+1)*512], k)
			}
		}
		r := &offsetGroup{raw: raw}
		view, e := f.ReaderView("data", "v", r, int64(len(original)), nil)
		if e != nil {
			t.Fatal(e)
		}
		hit := f.PageCandidate{Span: f.Span{Offset: toyStride, Length: 512}, Bytes: raw[:512]}
		_, header, ok, e := (Driver{}).groupHeader(t.Context(), f.Member{ID: "data", Role: "data", View: view, Size: int64(len(original))}, hit, int64(len(original)))
		if e != nil || !ok {
			return
		}
		if header.Slot != uint64(u32(raw, 520)) || header.Offset != toyStride || int64(header.Slot)*header.BlockSize*int64(u32(raw, 84)) != toyStride || header.Size > int64(len(original)) || header.Size <= toyStride || u32(raw, 520) != u32(raw, 1032) || !bytes.Equal(raw[512+64:512+80], raw[1024+296:1024+312]) {
			t.Fatal("inconsistent allocation group", header.Slot)
		}
		for i, k := range []int{224, 216, 312} {
			page := bytes.Clone(raw[i*512 : (i+1)*512])
			want := le.Uint32(page[k:])
			clear(page[k : k+4])
			if crc32.Checksum(page, table) != want {
				t.Fatal("bad checksum", i)
			}
		}
	})
}

type offsetGroup struct{ raw []byte }

func (r *offsetGroup) ReadAt(b []byte, p int64) (int, error) {
	clear(b)
	if p >= toyStride && p < toyStride+1536 {
		copy(b, r.raw[p-toyStride:])
	}
	return len(b), nil
}
