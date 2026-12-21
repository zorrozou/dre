package fat

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"testing"

	c "github.com/zorrozou/dre/pkg/cluster"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func caseFixture() ([]byte, []uint16) {
	raw := make([]byte, 131072)
	values := make([]uint16, 65536)
	for i := range values {
		v := uint16(i)
		if v >= 'a' && v <= 'z' {
			v -= 32
		}
		values[i] = v
		le.PutUint16(raw[i*2:], v)
	}
	return raw, values
}
func TestUpcaseValidation(t *testing.T) {
	b, want := caseFixture()
	compact := append(bytes.Clone(b[:256]), 0xff, 0xff, 0x80, 0xff)
	for _, in := range [][]byte{b, compact} {
		got, e := expandCase(in)
		if e != nil || !reflect.DeepEqual(got, want) {
			t.Fatal(e)
		}
	}
	corrupt := bytes.Clone(compact)
	corrupt[194] = 'a'
	for _, bad := range [][]byte{corrupt, compact[:258], compact[:259], compact[:256], {255, 255, 0, 0}, {255, 255, 255, 255, 255, 255, 1, 0}, append(bytes.Clone(compact), 1, 1)} {
		if _, e := expandCase(bad); !errors.Is(e, f.ErrCorrupt) {
			t.Fatalf("unexpected table length %d", len(bad))
		}
	}
}
func groupFixture() []slot {
	slots := []slot{{0, make([]byte, 32)}, {32, make([]byte, 32)}, {64, make([]byte, 32)}}
	slots[0].b[0], slots[0].b[1] = 0x85, 2
	stream := slots[1].b
	stream[0], stream[1], stream[3] = 0xc0, 3, 2
	le.PutUint64(stream[8:], 512)
	le.PutUint32(stream[20:], 8)
	le.PutUint64(stream[24:], 600)
	name := slots[2].b
	name[0], name[2], name[4] = 0xc1, 'a', 'B'
	// Independent low-byte-first name hash for "AB".
	le.PutUint16(stream[4:], 0x2029)
	le.PutUint16(slots[0].b[2:], exSetSum(slots))
	return slots
}
func TestExGroup(t *testing.T) {
	_, cases := caseFixture()
	ex := extended{upcase: cases}
	slots := groupFixture()
	n, why := ex.decodeGroup(slots)
	if why != "" || n.name != "aB" || n.size != 600 || n.initialized != 512 || n.first != 8 || !n.contiguous || n.deleted {
		t.Fatal(why, n)
	}
	for _, s := range slots {
		s.b[0] &= 127
	}
	n, why = ex.decodeGroup(slots)
	if why != "" || !n.deleted {
		t.Fatal(n, why)
	}
	for _, change := range [][3]int{{0, 2, 1}, {1, 0, 128}, {1, 1, 8}, {1, 3, 3}, {1, 4, 1}, {1, 10, 1}, {2, 2, 33}, {2, 6, 1}, {2, 0, 128}} {
		group := groupFixture()
		group[change[0]].b[change[1]] ^= byte(change[2])
		if change[0] != 0 {
			le.PutUint16(group[0].b[2:], exSetSum(group))
		}
		x, why := ex.decodeGroup(group)
		if why == "" || x.name != "" && !x.ambiguous {
			t.Fatal(change, x)
		}
	}
}
func TestExDeletedChain(t *testing.T) {
	ctx := t.Context()
	for _, busy := range []bool{false, true} {
		raw := make([]byte, 256)
		le.PutUint32(raw[8:], 6)
		le.PutUint32(raw[24:], 3)
		le.PutUint32(raw[12:], 0xffffffff)
		if busy {
			raw[90] = 1 << 4
		}
		v, e := f.ReaderView("v", "1", bytes.NewReader(raw), 256, nil)
		if e != nil {
			t.Fatal(e)
		}
		table, e := c.NewTable(v, f.Span{Length: 64}, 32, c.LSB0)
		if e != nil {
			t.Fatal(e)
		}
		bitmap, e := c.NewTable(v, f.Span{Offset: 90, Length: 2}, 1, c.LSB0)
		if e != nil {
			t.Fatal(e)
		}
		grid := c.Grid{First: 2, Area: f.Span{Offset: 100, Length: 128}, Unit: 16}
		s := scanner{volume: &volume{ex: &extended{bitmap: bitmap}, grid: grid, copies: []*c.Table{table}}}
		n := &file{deleted: true, first: 2, size: 45, initialized: 45}
		pieces, e := s.deletedEx(ctx, n)
		if e != nil {
			t.Fatal(e)
		}
		if busy {
			if len(pieces) != 2 || pieces[1].State != f.Missing {
				t.Fatal("followed a reused node", pieces)
			}
		} else if len(pieces) != 3 || pieces[0].First != 2 || pieces[1].First != 6 || pieces[2].First != 3 {
			t.Fatal(pieces)
		}
		cancel, stop := context.WithCancel(ctx)
		stop()
		if _, e = s.deletedEx(cancel, n); !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
	}
}
func FuzzExGroup(t *testing.F) {
	var sample []byte
	for _, s := range groupFixture() {
		sample = append(sample, s.b...)
	}
	t.Add(sample)
	_, table := caseFixture()
	ex := extended{upcase: table}
	t.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) < 96 || len(raw) > 19*32 {
			return
		}
		b := bytes.Clone(raw)
		var set []slot
		for i := 0; i+32 <= len(b); i += 32 {
			set = append(set, slot{int64(i), b[i : i+32]})
		}
		le.PutUint16(b[2:], exSetSum(set))
		n, why := ex.decodeGroup(set)
		if why == "" && (!fatName(n.name) || n.initialized > n.size || n.size < 0) {
			t.Fatal(n)
		}
	})
}
