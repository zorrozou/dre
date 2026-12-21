package lvm2

import (
	"bytes"
	"context"
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/zorrozou/dre/internal/content"
	c "github.com/zorrozou/dre/internal/contracts"
)

const meta = `contents = "Text Format Volume Group"
version = 1
vg {
id = "aaaaaa-aaaa-aaaa-aaaa-aaaa-aaaa-aaaaaa"
seqno = 5
extent_size = 128
physical_volumes {
pv0 {
id = "bbbbbb-bbbb-bbbb-bbbb-bbbb-bbbb-bbbbbb"
device = "/ignore/any/device"
pe_count = 7 pe_start = 2048 dev_size = 4096
}
}
logical_volumes {
vol {
id = "cccccc-cccc-cccc-cccc-cccc-cccc-cccccc"
# should not clear a quoted hash
status = ["VISIBLE", "READ"]
segment_count = 1
segment1 {
start_extent = 0 extent_count = 3
type = "striped"
stripe_count = 1
stripes = ["pv0", 1]
}
}
}
}
`

func TestTextLimitsAndRanges(t *testing.T) {
	g, e := decodeVG([]byte(meta))
	if e != nil || g.Sequence != 5 || len(g.PVs) != 1 || len(g.LVs) != 1 || !g.LVs[0].Visible || g.LVs[0].Size != 3*65536 || g.LVs[0].Segments[0].Columns[0].Start != 1 {
		t.Fatal(g, e)
	}
	for _, bad := range []string{
		meta + "version = 1", meta + "}", meta[:len(meta)-3], meta + " a=[1 2]", meta + " tail=true \x00version=1",
		strings.Repeat("nested {", 40) + strings.Repeat("}", 40), strings.Repeat("#", maxText+1),
		strings.Replace(meta, "seqno = 5", "seqno = -5", 1), strings.Replace(meta, "extent_size = 128", "extent_size = 9223372036854775807", 1),
		strings.Replace(meta, "pe_count = 7", "pe_count = 9999", 1),
		strings.Replace(meta, "aaaaaa-", "aaaaa/-", 1),
	} {
		if _, e := decodeVG([]byte(bad)); e == nil {
			t.Fatal("invalid input accepted", len(bad))
		}
	}
	for _, bad := range []string{strings.Replace(meta, "stripe_count = 1", "stripe_count = 0", 1),
		strings.Replace(meta, "start_extent = 0", "start_extent = 1", 1),
		strings.Replace(meta, "extent_count = 3", "extent_count = 7", 1),
		strings.Replace(meta, "segment_count = 1", "segment_count = 2", 1),
		strings.Replace(meta, "stripe_count = 1", "stripe_count = 18446744073709551615", 1),
	} {
		g, e := decodeVG([]byte(bad))
		if e != nil || len(g.LVs[0].Issues) == 0 {
			t.Fatal(g, e)
		}
	}
	for _, bad := range [][2]uint64{{0, 512}, {513, 512}, {512, 4096}, {math.MaxUint64, 1}, {512, math.MaxUint64}, {4096, 1}} {
		if _, e := ranges(c.Span{Length: 4096}, bad[0], bad[1]); e == nil {
			t.Fatal(bad)
		}
	}
}

func TestInspectBoundAndCancel(t *testing.T) {
	v, _ := content.NewSource(bytes.NewReader(make([]byte, 4096)), "a", c.ViewDescriptor{ID: "a", Version: "v", Read: c.Span{Length: 4096}}, nil, 11, 2048)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	in := map[string]content.View{"a": v}
	if _, e := Inspect(ctx, in, c.LVMInspectOptions{}); !errors.Is(e, context.Canceled) || v.ReadBytes() != 0 {
		t.Fatal(e)
	}
	r, e := Inspect(context.Background(), in, c.LVMInspectOptions{})
	if e != nil || r.Status != "unrecognized" || v.ReadBytes() != 2048 {
		t.Fatal(r, e)
	}
	if _, e := Inspect(context.Background(), in, c.LVMInspectOptions{}); !errors.Is(e, c.ErrBudget) {
		t.Fatal(e)
	}
}

func FuzzText(f *testing.F) {
	f.Add([]byte(meta))
	f.Add([]byte("a = [1,2] b { name = \"test\" }"))
	f.Add([]byte("a { b { c = [ ] }"))
	f.Fuzz(func(t *testing.T, b []byte) {
		if len(b) > maxText+1 {
			return
		}
		g, e := decodeVG(b)
		if e != nil {
			return
		}
		if g.ID == "" || g.Sequence == 0 || g.ExtentBytes <= 0 || len(g.PVs) == 0 {
			t.Fatal(g)
		}
		for _, lv := range g.LVs {
			for _, s := range lv.Segments {
				if !s.Valid() || s.End() > lv.Size {
					t.Fatal(lv)
				}
			}
		}
	})
}

func FuzzLabels(f *testing.F) {
	seed := make([]byte, 512)
	copy(seed, "LABELONE")
	le.PutUint32(seed[20:], 32)
	copy(seed[24:], "LVM2 001")
	copy(seed[32:], strings.Repeat("a", 32))
	le.PutUint64(seed[64:], 4096)
	le.PutUint64(seed[72:], 2048)
	f.Add(seed, uint32(20), uint64(32))
	f.Fuzz(func(t *testing.T, b []byte, at uint32, v uint64) {
		p := make([]byte, 512)
		copy(p, b)
		le.PutUint64(p[at%505:], v)
		le.PutUint32(p[16:], checksum(p[20:]))
		r, e := parseLabel(p, 0)
		if e != nil {
			return
		}
		if r.PV == "" || len(r.Data) == 0 {
			t.Fatal(r)
		}
		for _, s := range r.Data {
			if !(c.Span{Length: r.DeviceBytes}).Contains(s) {
				t.Fatal(s)
			}
		}
	})
}
