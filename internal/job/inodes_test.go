package job

import (
	c "github.com/zorrozou/dre/internal/contracts"
	"math"
	"testing"
)

func inspectionFixture() (*c.InodeReport, c.Span, c.Request) {
	q := c.Request{InspectInodes: []uint64{13, 14}}
	w := c.Span{Length: 1024 * 64}
	g := c.InodeGeometry{Superblock: c.Span{Offset: 1024, Length: 1024}, BlockSize: 1024, Blocks: 64, FirstOrdinary: 11, InodeSize: 256, Inodes: 32, Groups: 1, InodesPerGroup: 32, BlocksPerGroup: 64, DescriptorSize: 32, SuperCheck: "passed", TableCheck: "checked"}
	r := &c.InodeReport{Probe: c.Probe{Matched: true, BlockSize: 1024}, Geometry: &g, Status: "completed"}
	for _, n := range q.InspectInodes {
		id, bit := int64(0), uint8(n-1)%8
		row := c.InodeObservation{Number: n, State: "observed", Group: &id, Descriptor: &c.Span{Offset: 2048, Length: 32}, DescriptorCheck: "passed",
			BitmapByte: &c.Span{Offset: 3072 + int64(n-1)/8, Length: 1}, Bit: &bit, BitmapCheck: "passed", Allocation: "free",
			Record: &c.Span{Offset: 4096 + int64(n-1)*256, Length: 256}, RecordCheck: "passed",
			Fields: &c.InodeFields{Kind: "file", Mode: 0x8180, DTimeRaw: 1}}
		r.Observations = append(r.Observations, row)
	}
	return r, w, q
}

func TestInodeReportObservations(t *testing.T) {
	r, w, q := inspectionFixture()
	if !ValidInodeReport(r, w, q) {
		t.Fatal("two records from one group rejected")
	}
	for name, modify := range map[string]func(*c.InodeObservation){
		"duplicate":       func(o *c.InodeObservation) { o.Number = 13 },
		"group":           func(o *c.InodeObservation) { *o.Group = 1 },
		"descriptor":      func(o *c.InodeObservation) { o.Descriptor.Offset += 32 },
		"bitmap":          func(o *c.InodeObservation) { o.BitmapByte.Offset += 1024 },
		"wrong bit":       func(o *c.InodeObservation) { *o.Bit = 4 },
		"aliased record":  func(o *c.InodeObservation) { o.Record.Offset -= 256 },
		"moved table":     func(o *c.InodeObservation) { o.Record.Offset += 1024 },
		"record past end": func(o *c.InodeObservation) { o.Record.Offset = math.MaxInt64 },
		"absent field":    func(o *c.InodeObservation) { o.Fields = nil },
		"kind":            func(o *c.InodeObservation) { o.Fields.Kind = "directory" },
		"status":          func(o *c.InodeObservation) { o.State = "inconsistent_record" },
		"hidden":          func(o *c.InodeObservation) { o.State = "reserved"; o.Fields = nil },
		"unused":          func(o *c.InodeObservation) { o.State = "unused"; o.Fields = nil },
		"future":          func(o *c.InodeObservation) { o.State = "other" },
		"live":            func(o *c.InodeObservation) { o.Allocation = "allocated"; o.Fields.Links = 1; o.Fields.DTimeRaw = 0 },
		"allocation":      func(o *c.InodeObservation) { o.Allocation = "unknown" },
		"check":           func(o *c.InodeObservation) { o.BitmapCheck = "invalid" },
	} {
		r, w, q := inspectionFixture()
		modify(&r.Observations[1])
		if ValidInodeReport(r, w, q) {
			t.Errorf("accepted %s", name)
		}
	}
	for _, base := range []int64{1024, 2048, 3072, 60 * 1024} {
		r, w, q := inspectionFixture()
		for _, o := range r.Observations {
			o.Record.Offset += base - 4096
		}
		if ValidInodeReport(r, w, q) {
			t.Errorf("invalid table at %d", base)
		}
	}
}

func FuzzInodeReportBounds(f *testing.F) {
	f.Add(int64(1024), int64(256), int64(32), int64(3073), int64(7168))
	f.Add(int64(0), int64(-1), int64(math.MaxInt64), int64(math.MinInt64), int64(0))
	f.Fuzz(func(t *testing.T, block, stride, ipg, bm, off int64) {
		r, w, q := inspectionFixture()
		r.Probe.BlockSize = block
		r.Geometry.BlockSize = block
		r.Geometry.InodesPerGroup = ipg
		r.Geometry.InodeSize = stride
		r.Observations[0].BitmapByte.Offset = bm
		r.Observations[0].Record.Offset = off
		if ValidInodeReport(r, w, q) && (!w.Contains(*r.Observations[0].Record) || !w.Contains(*r.Observations[0].BitmapByte)) {
			t.Fatal("unbounded observation")
		}
	})
}
