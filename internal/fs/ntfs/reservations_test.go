package ntfs

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Exercise ownership decisions on logical intervals only. No physical
// volume or metadata payload is needed to check the exclusion rules.
func TestMetadataReservations(t *testing.T) {
	const cluster = 4096
	span := func(n, count int64) f.Span { return f.Span{Offset: n * cluster, Length: count * cluster} }
	for _, live := range []bool{false, true} {
		active := byte(0)
		var file record
		if live {
			active = 0xff
			file.flags = 1
		}
		view, err := f.ReaderView("allocation", "1", bytes.NewReader([]byte{active, active}), 2, nil)
		if err != nil {
			t.Fatal(err)
		}
		d := disk{geometry: geometry{cluster: cluster, limit: 16 * cluster}, m: f.Member{ID: "data"}, allocated: bitmap{view: view}}
		for _, w := range []f.Span{span(8, 1), span(4, 2), span(5, 2), span(4, 1), span(7, 1)} {
			if err := d.reserve(w, false); err != nil {
				t.Fatal(err)
			}
		}
		if err := d.reserve(span(10, 1), true); err != nil {
			t.Fatal(err)
		}
		d.system.normalize()
		d.lists.normalize()
		if !reflect.DeepEqual(d.system, reservedRanges{span(4, 5)}) || d.system.contains(4*cluster-1) || !d.system.contains(9*cluster-1) || d.system.contains(9*cluster) {
			t.Fatal(d.system)
		}
		// Three surviving intervals retain their original logical offsets and
		// exact end. The two gaps retain no input address or encoded stream.
		piece := f.Run{Span: f.Span{Length: 9*cluster - 19}, State: f.Data, Member: d.m.ID, Physical: 3 * cluster}
		runs, err := d.appendAllocated(t.Context(), nil, file, dataAttr, piece)
		want := []f.Run{
			{Span: span(0, 1), State: f.Data, Member: d.m.ID, Physical: 3 * cluster},
			{Span: span(1, 5), State: f.Missing, Reason: metadataConflict},
			{Span: span(6, 1), State: f.Data, Member: d.m.ID, Physical: 9 * cluster},
			{Span: span(7, 1), State: f.Missing, Reason: metadataConflict},
			{Span: f.Span{Offset: 8 * cluster, Length: cluster - 19}, State: f.Data, Member: d.m.ID, Physical: 11 * cluster},
		}
		if err != nil || !reflect.DeepEqual(runs, want) {
			t.Fatalf("live=%v: %+v %v", live, runs, err)
		}
		wantList := metadataConflict
		if live {
			wantList = ""
		}
		if why, err := d.clusterIssue(t.Context(), file, attrList, 10*cluster); err != nil || why != wantList {
			t.Fatal(why, err)
		}
		if why, err := d.clusterIssue(t.Context(), file, attrList, 8*cluster); err != nil || why != metadataConflict {
			t.Fatal(why, err)
		}
		cancelled, stop := context.WithCancel(t.Context())
		stop()
		if _, err := d.appendAllocated(cancelled, nil, file, dataAttr, piece); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if err := d.reserve(span(16, 1), false); !errors.Is(err, f.ErrRange) {
			t.Fatal(err)
		}
	}
}

func TestMetadataCollection(t *testing.T) {
	const block = 4096
	for _, tc := range []struct {
		name          string
		n             uint64
		flags         uint16
		kind          uint32
		protect, list bool
	}{
		{"table", 0, 1, dataAttr, true, false},
		{"mirror", 1, 1, dataAttr, true, false},
		{"journal", 2, 1, dataAttr, true, false},
		{"bitmap", 6, 1, dataAttr, true, false},
		{"boot", 7, 1, dataAttr, true, false},
		{"directory", 32, 3, 0xa0, true, false},
		{"live auxiliary", 32, 1, bitmapAttr, true, false},
		{"list", 32, 1, attrList, false, true},
		{"ordinary", 32, 1, dataAttr, false, false},
		{"deleted", 32, 0, dataAttr, false, false},
		{"former directory", 32, 2, 0xa0, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := disk{geometry: geometry{cluster: block, limit: 64 * block}}
			r := record{number: tc.n, flags: tc.flags, attrs: []attribute{
				{kind: tc.kind, nonresident: true, size: 1, joined: []f.Run{
					{Span: f.Span{Length: block}, State: f.Data, Physical: 3 * block},
					{Span: f.Span{Offset: block, Length: block}, State: f.Zero},
				}},
			}}
			if e := d.reserveRecord(t.Context(), r); e != nil {
				t.Fatal(e)
			}
			if d.system.contains(4*block-1) != tc.protect || d.lists.contains(3*block) != tc.list || d.system.contains(4*block) || d.system.contains(0) {
				t.Fatal(d.system, d.lists)
			}
		})
	}
}

func TestMetadataCompressedIsolation(t *testing.T) {
	d, a := compressionFixture(t, []byte{0x11, 1, 1, 1, 15, 0x11, 1, 2, 1, 15, 0}, 32, 2)
	refs, err := d.fileRuns(t.Context(), record{}, a)
	if err != nil || len(refs) != 2 || refs[0].Unit == nil || refs[1].Unit == nil {
		t.Fatal(refs, err)
	}
	for _, isList := range []bool{false, true} {
		d.system, d.lists = nil, nil
		if err := d.reserve(f.Span{Offset: refs[0].Unit.Inputs[0].Physical, Length: d.cluster}, isList); err != nil {
			t.Fatal(err)
		}
		got, err := d.fileRuns(t.Context(), record{}, a)
		if err != nil || len(got) != 2 || got[0].State != f.Missing || got[0].Unit != nil || got[0].Length != 65536 || !strings.Contains(got[0].Reason, metadataConflict) || !reflect.DeepEqual(got[1], refs[1]) {
			t.Fatal(got, err)
		}
	}
}

func TestReservationLookup(t *testing.T) {
	// Exhaustively compare every possible small pair against a direct oracle.
	for a := int64(0); a < 16; a++ {
		for b := a + 1; b <= 16; b++ {
			for c := int64(0); c < 16; c++ {
				for e := c + 1; e <= 16; e++ {
					r := reservedRanges{{Offset: a, Length: b - a}, {Offset: c, Length: e - c}}
					r.normalize()
					for p := int64(0); p <= 16; p++ {
						if r.contains(p) != (a <= p && p < b || c <= p && p < e) {
							t.Fatalf("%d %d %d %d: %d", a, b, c, e, p)
						}
					}
				}
			}
		}
	}
}
