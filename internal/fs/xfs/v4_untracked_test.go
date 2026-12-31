package xfs

import (
	"context"
	"errors"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
	u "github.com/zorrozou/dre/pkg/usage"
)

func untrackedFixture() *disk {
	a := ag{filesOK: true, spaceOK: true, extents: []region{{11, 23}}, inodes: []chunk{{first: 64, free: ^uint64(0)}, {first: 384}}}
	return &disk{geometry: geometry{v4: true, ags: 2, agbits: 5, inobits: 4, block: 4096, inodeSize: 256, inopb: 16, blocks: 53, agblocks: 30}, groups: []ag{a, a}}
}

func TestV4Untracked(t *testing.T) {
	d := untrackedFixture()
	for _, n := range []uint64{176, 197, 367, 512 + 176, 512 + 367} {
		p := d.untrackedV4Record(n)
		if p == nil || p.Length != 256 || p.Offset != int64((n/512)*30*4096+n%512*256) {
			t.Fatal(n, p)
		}
	}
	for _, n := range []uint64{0, 64, 127, 175, 368, 384, 480, 512 + 368, 512 + 384, 1024, ^uint64(0)} {
		if d.untrackedV4Record(n) != nil {
			t.Fatal("outside independently free set", n)
		}
	}
	for j, edit := range []func(*disk){
		func(d *disk) { d.v4 = false },
		func(d *disk) { d.groups[0].filesOK = false },
		func(d *disk) { d.groups[0].spaceOK = false },
		func(d *disk) { d.groups[0].mapUnknown = true },
		func(d *disk) { d.groups[0].refUnknown = true },
		func(d *disk) { d.groups[0].system = []region{{11, 12}} },
		func(d *disk) { d.groups[0].extents = nil },
		func(d *disk) { d.groups[0].inodes = []chunk{{first: 144}} },
		func(d *disk) { d.groups[0].inodes = []chunk{{first: 144, free: ^uint64(0)}} },
		func(d *disk) { d.groups[0].inodes = []chunk{{first: 144, free: ^uint64(0), holes: 65535}} },
		func(d *disk) { d.inopb = 8 },
		func(d *disk) { d.inobits = 7 },
		func(d *disk) { d.agbits = 37 },
		func(d *disk) { d.ags = 3 },
	} {
		d := untrackedFixture()
		edit(d)
		if d.untrackedV4Record(177) != nil {
			t.Fatal(j)
		}
	}
	m, e := (Driver{}).SelectMethods([]string{"v4-released-names"})
	if e != nil {
		t.Fatal(e)
	}
	if _, ok := m.(u.Provider); ok {
		t.Fatal("implicit allocation")
	}
	dev, ok := m.(f.MultiDevice)
	slot := f.Slot{ID: "data", Role: "data", Size: 1234}
	if !ok || dev.ValidateMembers([]f.Slot{slot}) != nil {
		t.Fatal("primary member")
	}
	for _, a := range [][]f.Slot{nil, {slot, slot}, {{ID: "ext", Role: "data", Size: 1}}, {{ID: "data", Role: "log", Size: 1}}, {{ID: "data", Role: "data", Size: 0}}, {{ID: "data", Role: "data", Size: 1234, Missing: true}}} {
		if dev.ValidateMembers(a) == nil {
			t.Fatal(a)
		}
	}
	if _, ok := f.ForDirectoryInspection(m, true); !ok {
		t.Fatal("no inspector")
	}
	if _, ok := f.ForDirectoryInspection(m, false); ok {
		t.Fatal("implicit inspector")
	}
	if _, e := m.Open(t.Context(), f.Volume{}, f.Probe{}); !errors.Is(e, f.ErrRange) {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := m.Open(ctx, f.Volume{}, f.Probe{}); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if _, e := (Driver{}).SelectMethods([]string{"v4-owners", "v4-released-names"}); e == nil {
		t.Fatal("combined selection")
	}
}

func FuzzV4Untracked(fz *testing.F) {
	fz.Add(uint64(177), byte(0))
	fz.Add(uint64(879), byte(1))
	fz.Add(^uint64(0), byte(0))
	fz.Fuzz(func(t *testing.T, key uint64, flags byte) {
		d := untrackedFixture()
		if flags&1 != 0 {
			key %= 1024
		}
		group, local := key/512, key%512
		for i := range d.groups {
			d.groups[i].filesOK = flags&2 == 0
			d.groups[i].spaceOK = flags&4 == 0
			if flags&8 != 0 {
				d.groups[i].system = []region{{14, 18}}
			}
		}
		expected := flags&6 == 0 && group < 2 && local >= 176 && local < 368 && !(flags&8 != 0 && local >= 224 && local < 288)
		p := d.untrackedV4Record(key)
		if (p != nil) != expected || expected && (p.Offset != int64(group*30*4096+local*256) || p.Length != 256) {
			t.Fatal(key, flags, p)
		}
	})
}
