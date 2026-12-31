package ntfs

import (
	"bytes"
	"context"
	"errors"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func testIndexPage(branch bool) []byte {
	_, _, leaf := nameLeaf()
	b := make([]byte, 512)
	copy(b, "INDX")
	b[4], b[6], b[16] = 40, 2, 18
	b[24], b[28] = 24, 128
	le.PutUint32(b[32:], 488)
	b[40], b[510] = 11, 11
	copy(b[48:], leaf[32:])
	if branch {
		b[28], b[36] = 144, 1
		b[56], b[60] = 96, 1
		clear(b[136:160])
		b[136], b[152], b[156], b[160] = 7, 24, 3, 12
	}
	return b
}

func TestIndexPage(t *testing.T) {
	for _, branch := range []bool{false, true} {
		raw := testIndexPage(branch)
		parent := ref{28, 7}
		node, err := decodePage(raw, 512, parent, 18)
		if err != nil || len(node.keys) != 1 || node.keys[0].id != (ref{61, 4}) ||
			node.keys[0].at != 48 || node.keys[0].page == nil || *node.keys[0].page != 18 {
			t.Fatal(node, err)
		}
		if branch && (len(node.children) != 2 || node.children[0] != 7 || node.children[1] != 12) ||
			!branch && len(node.children) != 0 {
			t.Fatal(node)
		}
		for _, at := range []int{0, 4, 6, 16, 24, 28, 32, 36, 40, 56, 58, 60, 62, 64, 70, 128, 510} {
			damaged := bytes.Clone(raw)
			damaged[at] ^= 1
			result, err := decodePage(damaged, 512, parent, 18)
			if err == nil || len(result.keys)+len(result.children) != 0 {
				t.Fatal(at, result)
			}
		}
	}
}

func TestIndexPageMethods(t *testing.T) {
	for _, c := range []struct {
		names []string
		want  f.Driver
	}{
		{[]string{"standard"}, Driver{}},
		{[]string{"root-index"}, Driver{rootPages: true}},
		{[]string{"root-index", "root-index"}, nil},
		{[]string{"standard", "root-index"}, Driver{rootPages: true}},
		{[]string{"root-index", "directory-index"}, Driver{rootPages: true, directoryPages: true}},
		{[]string{"root-index", "backup-boot"}, tailDriver{rootPages: true}},
		{[]string{"root-index", "bitmap-mirror"}, bitmapMirrorDriver{rootPages: true}},
		{[]string{"backup-boot", "bitmap-mirror", "directory-index", "root-index"}, tailDriver{rootPages: true, bitmapMirror: true, directoryPages: true}},
		{[]string{"backup-boot"}, tailDriver{}},
		{[]string{"bitmap-mirror"}, bitmapMirrorDriver{}},
		{[]string{"directory-index", "bitmap-mirror"}, bitmapMirrorDriver{directoryPages: true}},
		{[]string{"bitmap-mirror", "backup-boot"}, tailDriver{bitmapMirror: true}},
		{[]string{"backup-boot", "bitmap-mirror", "directory-index"}, tailDriver{bitmapMirror: true, directoryPages: true}},
		{[]string{"bitmap-mirror", "bitmap-mirror"}, nil},
		{[]string{"standard", "bitmap-mirror"}, nil},
		{[]string{"bitmap-mirror", "standard"}, nil},
		{[]string{"directory-index"}, Driver{directoryPages: true}},
		{[]string{"directory-index", "standard"}, Driver{directoryPages: true}},
		{[]string{"backup-boot", "directory-index"}, tailDriver{directoryPages: true}},
		{[]string{"directory-index", "backup-boot"}, tailDriver{directoryPages: true}},
		{nil, nil},
		{[]string{""}, nil},
		{[]string{"backup-boot", "standard"}, nil},
		{[]string{"standard", "backup-boot", "directory-index"}, nil},
		{[]string{"standard", "standard"}, nil},
		{[]string{"directory-index", "directory-index"}, nil},
	} {
		got, err := (Driver{}).SelectMethods(c.names)
		if got != c.want || c.want == nil && !errors.Is(err, f.ErrRange) || c.want != nil && err != nil {
			t.Fatal(c.names, got, err)
		}
	}
}

func TestIndexPageClaims(t *testing.T) {
	span := func(i, n int64) f.Span { return f.Span{Offset: i, Length: n} }
	d := &disk{
		system: reservedRanges{span(6, 3), span(0, 3), span(17, 2), span(5, 1), span(12, 1), span(14, 2)},
		lists:  reservedRanges{span(13, 1), span(3, 1), span(14, 2)},
	}
	c := pageClaims{runs: []f.Span{span(4, 7), span(18, 3)}}
	c.seal(d)
	if c.unknown || len(c.single) != 4 || !c.single[span(0, 3)] || !c.single[span(3, 1)] ||
		!c.single[span(12, 1)] || !c.single[span(13, 1)] {
		t.Fatal(c.single)
	}
	for _, d := range []*disk{{unknownMetadata: 1}, {unavailable: 1}, {system: make(reservedRanges, maxIndexClaims+1)}} {
		var c pageClaims
		c.seal(d)
		if !c.unknown || c.single != nil {
			t.Fatal(c.unknown, len(c.single))
		}
	}
}

func TestIndexPageLimits(t *testing.T) {
	g, r, _ := nameLeaf()
	alloc := attribute{name: "$I30", kind: 0xa0, nonresident: true}
	bitmap := attribute{name: "$I30", kind: bitmapAttr, bytes: []byte{1}}
	d := &disk{geometry: g, parents: map[uint64]record{}}
	for i, size := range []int64{0, -1, 1, 4095, maxIndexTreeBytes + 4096} {
		r.number = uint64(27 + i)
		alloc.size, alloc.initialized = size, size
		r.attrs = []attribute{r.attrs[0], alloc, bitmap}
		d.parents[r.number] = r
	}
	if err := d.collectPages(context.Background(), &pageClaims{}, Driver{directoryPages: true}); err != nil || d.pageIssues != len(d.parents) {
		t.Fatal(err, d.pageIssues)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := d.collectPages(ctx, &pageClaims{}, Driver{directoryPages: true}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func FuzzIndexPage(fz *testing.F) {
	for _, b := range [][]byte{testIndexPage(false), testIndexPage(true), {}, make([]byte, 4096)} {
		fz.Add(b)
	}
	fz.Fuzz(func(t *testing.T, b []byte) {
		if len(b) > 65536 {
			return
		}
		if len(b) > 0 && len(b) < 512 {
			// Mutate fields inside a valid page as well as feeding
			// arbitrary bytes to the outer fixup and size checks.
			page := testIndexPage(b[0]&1 != 0)
			for i := 1; i+1 < len(b); i += 2 {
				page[16+int(b[i])] ^= b[i+1]
			}
			b = page
		}
		original := bytes.Clone(b)
		parent := ref{28, 7}
		node, err := decodePage(b, 512, parent, 18)
		if !bytes.Equal(original, b) {
			t.Fatal("changed input")
		}
		if err != nil {
			if len(node.children)+len(node.keys) > 0 {
				t.Fatal("partial index")
			}
			return
		}
		fixed, _, _, e := fixup(b, "INDX", 512)
		if e != nil || u64(fixed, 16) != 18 || len(b)%512 != 0 {
			t.Fatal(e)
		}
		end := 24 + int(u32(fixed, 28))
		if end > len(b) || end%8 != 0 {
			t.Fatal(end)
		}
		last := 0
		for _, k := range node.keys {
			if k.at%8 != 0 || k.at <= last || k.at+82+len(k.label.raw) > end-16 ||
				k.page == nil || *k.page != 18 || k.label.parent != parent || k.id.seq == 0 || k.id.index < 24 ||
				reference(u64(fixed, k.at)) != k.id || string(fixed[k.at+82:k.at+82+len(k.label.raw)]) != k.label.raw {
				t.Fatal(k)
			}
			last = k.at
		}
	})
}
