package flash_test

import (
	"bytes"
	"testing"

	m "github.com/zorrozou/dre/pkg/flash"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Two physical copies have separate page and tag captures. This miniature
// format uses a byte tag as an already normalized sequence number.
func TestKeepUnreadableOwner(t *testing.T) {
	open := func(id string, b []byte) f.View {
		v, e := f.ReaderView(id, "point-7", bytes.NewReader(b), int64(len(b)), nil)
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	v, e := m.NewPages("payload", m.Geometry{PageSize: 4, SpareSize: 1, PagesPerBlock: 1}, open("data", []byte("goodxxxx")), open("tags", []byte{7, 9}), []m.Mark{{Area: m.Main, Index: 1, Condition: m.Uncorrectable, Source: "capture report 1"}})
	if e != nil {
		t.Fatal(e)
	}
	k := m.Key{Image: "point-7", Volume: "one", Logical: 0}
	var owners []m.Candidate
	for i := int64(0); i < v.Count(); i++ {
		p, e := v.ReadPage(t.Context(), i)
		if e != nil || len(p.Tags) != 1 || p.BlockMark.Condition == m.Bad {
			t.Fatal(e, p.Location)
		}
		state := m.Present
		if p.Data == nil {
			state = m.Unavailable
		}
		owners = append(owners, m.Candidate{Key: k, Physical: p.Block, Order: uint64(p.Tags[0]), State: state, Source: p.Spare.Member})
	}
	pick, e := m.Choose(t.Context(), k, owners)
	if e != nil || pick.State != m.Unavailable || pick.Reverted || pick.Observed[0].Physical != 1 {
		t.Fatal(pick, e)
	}
}
