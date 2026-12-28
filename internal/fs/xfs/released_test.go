package xfs

import (
	"bytes"
	"context"
	"errors"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"testing"
)

func releaseCase() (*disk, releaseRange, []inode) {
	d, h := rtSequence()
	d.inodeSize, d.inopb, d.inobits, d.agbits = 512, 8, 3, 7
	d.blocks, d.ags, d.agblocks = 128, 1, 128
	d.groups = []ag{{filesOK: true, spaceOK: true, inodes: []chunk{{first: 128}, {first: 256}}, extents: []region{{24, 32}}, system: []region{{0, 16}, {32, 40}}}}
	d.releases = newReleaseIndex()
	d.releases.complete = true
	r := releaseRange{192, h[4].lsn, h[0].lsn}
	d.releases.created[192] = r.created
	d.releases.cancelled[192], d.releases.cancelled[224] = r.cancelled, r.cancelled
	for i := range h {
		h[i].number = r.number
		h[i].releaseMapped = true
	}
	return d, r, h
}

func TestReleasedChunkProof(t *testing.T) {
	for _, m := range [][]string{{"released"}, {"journal", "released"}, {"released", "standard"}} {
		cfg, e := (Driver{}).SelectMethods(m)
		if e != nil || cfg.(Driver).methods&released == 0 || cfg.(Driver).RequiresLiveGrant() {
			t.Fatal(m, e)
		}
	}
	if released.examineSlot(true, true, true) || released.examineSlot(false, false, false) || released.acceptVersion(true, false) {
		t.Fatal("ordinary slot selected")
	}
	d, r, _ := releaseCase()
	for n := uint64(192); n < 256; n++ {
		got, ok := d.releasedRange(n)
		if !ok || got.number != n || got.created != r.created || got.cancelled != r.cancelled {
			t.Fatal(n, got)
		}
	}
	for _, n := range []uint64{0, 191, 256, 1 << 60, ^uint64(0)} {
		if _, ok := d.releasedRange(n); ok {
			t.Fatal(n)
		}
	}
	failures := []func(*disk){
		func(d *disk) { d.releases = nil },
		func(d *disk) { d.releases.complete = false },
		func(d *disk) { d.releases.invalid = true },
		func(d *disk) { delete(d.releases.created, 192) },
		func(d *disk) { delete(d.releases.cancelled, 224) },
		func(d *disk) { delete(d.releases.cancelled, 192) },
		func(d *disk) { d.releases.cancelled[224]++ },
		func(d *disk) { d.releases.created[192] = r.cancelled },
		func(d *disk) { d.logHead = r.cancelled },
		func(d *disk) { d.logstart = 31; d.logblocks = 1 },
		func(d *disk) { d.groups[0].spaceOK = false },
		func(d *disk) { d.groups[0].filesOK = false },
		func(d *disk) { d.groups[0].extents = []region{{24, 28}, {29, 32}} },
		func(d *disk) { d.groups[0].system = []region{{26, 27}} },
		func(d *disk) { d.groups[0].system = []region{{23, 25}} },
		func(d *disk) { d.groups[0].inodes = []chunk{{first: 192, holes: 0xffff, free: ^uint64(0)}} },
		func(d *disk) { d.groups[0].inodes[0].first++ },
		func(d *disk) { d.groups[0].inodes[1].first-- },
		func(d *disk) { d.agblocks-- },
		func(d *disk) { d.inodeSize *= 2 },
		func(d *disk) { d.releases.add(d.releases.created, 192, r.created) },
		func(d *disk) { d.releases.add(d.releases.cancelled, 224, r.cancelled) },
	}
	for i, edit := range failures {
		d, r, _ := releaseCase()
		edit(d)
		if _, ok := d.releasedRange(r.number); ok {
			t.Fatalf("range conflict %d", i)
		}
	}
	t.Log(len(failures), "range conflicts")
}

func TestReleasedVersions(t *testing.T) {
	ctx := context.Background()
	d, r, h := releaseCase()
	for _, pick := range [][]int{{0, 4}, {0, 3, 4}, {0, 2, 4}, {0, 1, 2, 3, 4}, {0, 1, 4}} {
		var seq []inode
		for _, idx := range pick {
			seq = append(seq, h[idx])
		}
		got, ok, e := d.releasedVersion(ctx, r, seq)
		if e != nil || !ok || got.lsn != r.created || !bytes.Equal(got.body, h[4].body) {
			t.Fatal(pick, e)
		}
	}
	failed := []func([]inode){
		func(v []inode) { v[0].gen++ }, func(v []inode) { v[0].gen = 0 },
		func(v []inode) { v[0].mode = regular }, func(v []inode) { v[0].links = 1 },
		func(v []inode) { v[0].birth = 0 }, func(v []inode) { v[0].size = 1 },
		func(v []inode) { v[0].count = 1 }, func(v []inode) { v[0].lsn++ },
		func(v []inode) { v[1].birth++ }, func(v []inode) { v[1].lsn = v[0].lsn },
		func(v []inode) { v[2].body = rtHistoryExtent(0, 44, 16, false) },
		func(v []inode) { v[2].links = 1 }, func(v []inode) { v[2].gen++ },
		func(v []inode) { v[2].realtime = false }, func(v []inode) { v[2].number++ },
		func(v []inode) { v[3].size-- }, func(v []inode) { v[3].body[8] ^= 1 },
		func(v []inode) { v[3].lsn = v[4].lsn }, func(v []inode) { v[3].links = 1 },
		func(v []inode) { v[4].links = 0 }, func(v []inode) { v[4].lsn++ },
		func(v []inode) { v[4].format = btree }, func(v []inode) { v[4].size = 0 },
		func(v []inode) { v[4].number++ }, func(v []inode) { v[4].realtime = false },
		func(v []inode) { v[4].body[0] |= 128 }, func(v []inode) { v[4].size += 4096 },
	}
	for i, edit := range failed {
		d, r, h := releaseCase()
		edit(h)
		if _, ok, _ := d.releasedVersion(ctx, r, h); ok {
			t.Fatalf("history conflict %d", i)
		}
	}
	for i := range h {
		d, r, h := releaseCase()
		h[i].releaseMapped = false
		if _, ok, _ := d.releasedVersion(ctx, r, h); ok {
			t.Fatal(i)
		}
	}
	t.Log(len(failed)+len(h), "version conflicts")
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, e := d.releasedVersion(stopped, r, h); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}

func TestReleasedClaims(t *testing.T) {
	d, r, h := releaseCase()
	ctx := context.Background()
	const size = 1 << 20
	rt, err := f.ReaderView("fast", "1", bytes.NewReader(make([]byte, size)), size, nil)
	if err != nil {
		t.Fatal(err)
	}
	d.id = "test"
	d.rt = f.Member{ID: "fast", Role: rtRole, Version: "1", Size: size, View: rt}
	d.rtSpace.extents = []region{{40, 60}}
	s := scanner{d: d, hist: map[uint64][]inode{r.number: h}, methods: released}
	check := func(name string, allow bool) {
		t.Helper()
		var e error
		s.rtUsage, e = s.claimsFor(ctx, d.rt, true)
		if e != nil {
			t.Fatal(name, e)
		}
		o, ok, e := s.releasedObject(ctx, r)
		if e != nil || ok != allow {
			t.Fatal(name, ok, e)
		}
		if ok && (!o.RequirePartial || o.Status != f.Historical || len(o.Links) != 0 || len(o.Runs) == 0 || o.Size != 71047) {
			t.Fatal(o)
		}
	}
	check("original", true)
	for _, p := range []int64{40, 48, 57} {
		d.rtSpace.extents = []region{{40, p}, {p + 1, 60}}
		check("partly occupied", false)
	}
	d.rtSpace.extents = []region{{40, 60}}
	d.rtSpace.spaceOK = false
	check("bitmap withheld", false)
	d.rtSpace.spaceOK = true
	other := h[len(h)-1]
	other.number++
	for i, delta := range []int64{0, 1, 100, -1} {
		other.lsn = uint64(int64(r.created) + delta)
		s.hist[other.number] = []inode{other}
		check("other owner", i == 3)
	}
	other.lsn = r.created
	other.body = append(rtHistoryExtent(0, 60, 18, false), rtHistoryExtent(18, 78, 2, true)...)
	s.hist[other.number] = []inode{other}
	check("adjacent", true)
}

func releaseHeader(creation bool) []byte {
	b := make([]byte, 36)
	le.PutUint16(b[2:], 1)
	if creation {
		le.PutUint16(b, 0x123f)
		be.PutUint32(b[8:], 24)
		be.PutUint32(b[12:], 64)
		be.PutUint32(b[16:], 512)
		be.PutUint32(b[20:], 8)
		return b[:28]
	}
	le.PutUint16(b, 0x123c)
	le.PutUint16(b[4:], 2)
	le.PutUint16(b[6:], 32)
	le.PutUint64(b[8:], 224)
	le.PutUint32(b[16:], 4)
	return b
}

func TestReleasedIndexLimits(t *testing.T) {
	d, r, _ := releaseCase()
	d.releases = newReleaseIndex()
	a, b := releaseHeader(true), releaseHeader(false)
	if e := d.releaseItem(a, 1, r.created); e != nil {
		t.Fatal(e)
	}
	if e := d.releaseItem(b, 1, r.cancelled); e != nil {
		t.Fatal(e)
	}
	le.PutUint64(b[8:], 192)
	if e := d.releaseItem(b, 1, r.cancelled); e != nil {
		t.Fatal(e)
	}
	d.releases.complete = true
	if _, ok := d.releasedRange(192); !ok {
		t.Fatal("valid pair")
	}
	le.PutUint64(b[8:], 216)
	le.PutUint16(b[6:], 16)
	if e := d.releaseItem(b, 1, r.cancelled); e != nil {
		t.Fatal(e)
	}
	if _, ok := d.releasedRange(192); ok {
		t.Fatal("overlap across boundary")
	}
	for i := 0; i < 1<<16; i++ {
		d.releases.created[uint64(i)] = 1
	}
	if e := d.releaseItem(a, 1, r.created); !errors.Is(e, f.ErrBudget) {
		t.Fatal(e)
	}
}

// Compare accepted evidence with an independently constructed exact
// layout. The ICREATE seed is deliberately free to vary.
func FuzzReleasedItem(t *testing.F) {
	for _, create := range []bool{true, false} {
		seed := releaseHeader(create)
		t.Add(seed, uint8(1))
		for i := range seed {
			b := bytes.Clone(seed)
			b[i] ^= 1
			t.Add(b, uint8(1))
		}
	}
	t.Fuzz(func(t *testing.T, b []byte, parts uint8) {
		if len(b) < 4 || len(b) > 70 || le.Uint16(b[2:]) != uint16(parts) || parts == 0 {
			return
		}
		d, r, _ := releaseCase()
		if le.Uint16(b) == 0x123f {
			delete(d.releases.created, 192)
			if e := d.releaseItem(b, int(parts), r.created); e != nil {
				t.Fatal(e)
			}
			_, ok := d.releasedRange(r.number)
			want := parts == 1 && len(b) == 28 && bytes.Equal(b[:24], releaseHeader(true)[:24])
			if ok != want {
				t.Fatalf("create %x %v", b, ok)
			}
		} else {
			delete(d.releases.cancelled, 224)
			if e := d.releaseItem(b, int(parts), r.cancelled); e != nil {
				t.Fatal(e)
			}
			_, ok := d.releasedRange(r.number)
			want := parts == 1 && bytes.Equal(b, releaseHeader(false))
			if ok != want {
				t.Fatalf("cancel %x %v", b, ok)
			}
		}
	})
}
