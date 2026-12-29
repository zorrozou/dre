package xfs

import (
	"context"
	"slices"
	"testing"
)

func testFreeItem(kind uint16, key, block uint64, length uint32) []byte {
	b := make([]byte, 32)
	le.PutUint16(b, kind)
	le.PutUint16(b[2:], 1)
	le.PutUint32(b[4:], 1)
	le.PutUint64(b[8:], key)
	le.PutUint64(b[16:], block)
	le.PutUint32(b[24:], length)
	return b
}

func TestDeferredChunkCommit(t *testing.T) {
	const b = 4096
	area := func() (*disk, *dataRelease, releaseRange) {
		d := &disk{geometry: geometry{agbits: 7, inobits: 3, inopb: 8, agblocks: 112, ags: 2, blocks: 210, block: b, inodeSize: 512},
			cleanEndpoint: true, logHead: 70, releases: newReleaseIndex()}
		d.releases.complete = true
		a := newDataRelease(d)
		d.releases.data = a
		a.images[spaceImage{1, 40}] = true
		// The second AG starts at block 112, not 128.
		return d, a, releaseRange{number: 152*8 + 7, created: 10, cancelled: 40}
	}
	makeRecord := func(at uint64, items ...[]byte) logRecord { return logRecord{lsn: at, freeItems: items} }
	intent := testFreeItem(extentFreeIntent, 57, 152, 8)
	done := testFreeItem(extentFreeDone, 57, 152, 8)
	start, last := makeRecord(40, intent), makeRecord(49, done)
	multi := append(slices.Clone(done), done[16:]...)
	le.PutUint32(multi[4:], 2)
	for name, seq := range map[string][]logRecord{
		"exact":                   {last, start},
		"unrelated id reuse":      {last, start, makeRecord(38, testFreeItem(extentFreeDone, 57, 176, 8)), makeRecord(35, testFreeItem(extentFreeIntent, 57, 176, 8))},
		"no completion":           {start},
		"no intent":               {last},
		"intermediate":            {last, makeRecord(47), start},
		"completion not later":    {makeRecord(40, done), start},
		"reversed":                {start, last},
		"unrelated cancellation":  {last, makeRecord(39, intent)},
		"duplicate intent":        {last, start, start},
		"duplicate completion":    {last, last, start},
		"same transaction":        {makeRecord(40, intent, done)},
		"mismatched id":           {makeRecord(49, testFreeItem(extentFreeDone, 56, 152, 8)), start},
		"wrong range":             {makeRecord(49, testFreeItem(extentFreeDone, 57, 151, 8)), start},
		"outside last AG":         {last, start, makeRecord(11, testFreeItem(extentFreeDone, 41, 224, 8))},
		"wrong group":             {makeRecord(49, testFreeItem(extentFreeDone, 57, 24, 8)), start},
		"partial change":          {last, start, makeRecord(38, testFreeItem(extentFreeIntent, 21, 159, 3))},
		"earlier overlap":         {last, start, makeRecord(27, testFreeItem(extentFreeDone, 31, 150, 3))},
		"later overlap":           {makeRecord(56, testFreeItem(extentFreeIntent, 19, 151, 2)), last, start},
		"identical repeated pair": {last, start, makeRecord(22, done), makeRecord(19, intent)},
		"several extents":         {makeRecord(49, multi), start},
		"several items":           {makeRecord(49, done, testFreeItem(extentFreeDone, 73, 160, 8)), start},
		"wrong id zero":           {makeRecord(49, testFreeItem(extentFreeDone, 0, 152, 8)), start},
		"bad length":              {makeRecord(49, done[:28]), start},
		"invalid item":            {last, start, makeRecord(36, nil)},
	} {
		t.Run(name, func(t *testing.T) {
			d, a, r := area()
			for _, row := range seq {
				a.deferred.observe(d, row)
			}
			want := r.cancelled
			if name == "exact" || name == "unrelated id reuse" {
				want = 49
			}
			if at := a.homeTiming(d, r).done; at != want {
				t.Fatal(at, want)
			}
		})
	}
	for i, alter := range []func(*disk, *dataRelease){
		func(d *disk, _ *dataRelease) { d.cleanEndpoint = false },
		func(d *disk, _ *dataRelease) { d.activeTail = 3 },
		func(d *disk, _ *dataRelease) { d.logHead = 49 },
		func(d *disk, _ *dataRelease) { d.releases.invalid = true },
		func(d *disk, _ *dataRelease) { d.releases.complete = false },
		func(_ *disk, a *dataRelease) { delete(a.images, spaceImage{1, 40}) },
		func(_ *disk, a *dataRelease) {
			a.deferred.visits = 1 << 16
			a.deferred.observe(a.space.d, makeRecord(33, done))
		},
	} {
		d, a, r := area()
		a.deferred.observe(d, last)
		a.deferred.observe(d, start)
		alter(d, a)
		if at := a.homeTiming(d, r).done; at != r.cancelled {
			t.Fatal(i, at)
		}
	}
}

func TestFreeItemsFromLog(t *testing.T) {
	d := &disk{geometry: geometry{agbits: 7, agblocks: 128, ags: 1, blocks: 128}, releases: newReleaseIndex()}
	a := newDataRelease(d)
	d.releases.data = a
	header := make([]byte, 16)
	copy(header, "NART")
	le.PutUint32(header[8:], 7)
	le.PutUint32(header[12:], 1)
	for _, step := range []struct {
		kind uint16
		at   uint64
	}{{extentFreeDone, 54}, {extentFreeIntent, 51}} {
		item := testFreeItem(step.kind, 38, 24, 8)
		r, e := d.logItems(logRecord{lsn: step.at}, 7, [][]byte{header, item})
		if e != nil || len(r.freeItems) != 1 {
			t.Fatal(e, len(r.freeItems))
		}
		if e := a.capture(context.Background(), r); e != nil {
			t.Fatal(e)
		}
	}
	if p := a.deferred.byBlock[24]; p != (chunkFree{intent: 51, done: 54}) {
		t.Fatal(p)
	}
	for _, off := range []int{0, 2, 4, 8, 16, 24, 28, 31} {
		item := testFreeItem(extentFreeDone, 38, 24, 8)
		item[off] ^= 1
		var x deferredChunks
		x.observe(d, logRecord{lsn: 54, freeItems: [][]byte{item}})
		x.observe(d, logRecord{lsn: 51, freeItems: [][]byte{testFreeItem(extentFreeIntent, 38, 24, 8)}})
		if x.byBlock[24].intent != 0 {
			t.Fatal(off, x.byBlock[24])
		}
	}
}

func FuzzDeferredChunkPair(f *testing.F) {
	f.Add(testFreeItem(extentFreeDone, 3, 24, 8), testFreeItem(extentFreeIntent, 3, 24, 8))
	f.Add([]byte{1}, []byte{2})
	f.Fuzz(func(t *testing.T, done, intent []byte) {
		d := &disk{geometry: geometry{agbits: 7, agblocks: 128, ags: 1, blocks: 128}}
		var x deferredChunks
		x.observe(d, logRecord{lsn: 19, freeItems: [][]byte{done}})
		x.observe(d, logRecord{lsn: 15, freeItems: [][]byte{intent}})
		for block, p := range x.byBlock {
			if p.intent == 0 {
				continue
			}
			if p.intent != 15 || p.done != 19 || block < 0 || block%8 != 0 || block > 120 || len(intent) != 32 || len(done) != 32 {
				t.Fatal(block, p)
			}
			key := le.Uint64(intent[8:])
			if key == 0 || !slices.Equal(intent, testFreeItem(extentFreeIntent, key, uint64(block), 8)) || !slices.Equal(done, testFreeItem(extentFreeDone, key, uint64(block), 8)) {
				t.Fatal(block, p)
			}
		}
	})
}

func TestChunkSharedCompletion(t *testing.T) {
	// The second AG starts at 112. Encoded block 152 maps to block 136.
	d := &disk{geometry: geometry{agbits: 7, inobits: 3, inopb: 8, agblocks: 112, ags: 2, blocks: 210, block: 4096, inodeSize: 512},
		cleanEndpoint: true, logHead: 80, releases: newReleaseIndex()}
	d.releases.complete = true
	r := releaseRange{number: 152*8 + 7, created: 10, cancelled: 40}
	seq := func(a uint64, b uint64, n uint32) []logRecord {
		return []logRecord{
			{lsn: 58, freeItems: [][]byte{testFreeItem(extentFreeDone, a, b, n)}},
			{lsn: 49, freeItems: [][]byte{testFreeItem(extentFreeDone, 7, 152, 8), testFreeItem(extentFreeIntent, a, b, n)}},
			{lsn: 40, freeItems: [][]byte{testFreeItem(extentFreeIntent, 7, 152, 8)}},
		}
	}
	check := func(rows []logRecord, start, length int64) {
		t.Helper()
		a := newDataRelease(d)
		d.releases.data = a
		a.images[spaceImage{1, 40}] = true
		for _, row := range rows {
			a.deferred.observe(d, row)
		}
		want := chunkFree{done: 40}
		if length > 0 {
			want = chunkFree{intent: 40, done: 49, follow: 58, otherStart: start, otherLength: length}
		}
		if got := a.homeTiming(d, r); got != want {
			t.Fatalf("got %+v want %+v", got, want)
		}
	}
	for _, row := range []struct {
		block  uint64
		length uint32
		start  int64
	}{
		{160, 18, 144}, {147, 5, 131}, {24, 8, 24},
	} {
		check(seq(14, row.block, row.length), row.start, int64(row.length))
	}
	check(seq(7, 160, 18), 0, 0)
	check(seq(0, 160, 18), 0, 0)
	check(seq(14, 151, 2), 0, 0)
	check(seq(14, 159, 3), 0, 0)
	check(seq(14, 224, 10), 0, 0)
	for name, alter := range map[string]func([]logRecord) []logRecord{
		"unconfirmed": func(v []logRecord) []logRecord { return v[1:] },
		"intervening": func(v []logRecord) []logRecord { return slices.Insert(v, 1, logRecord{lsn: 57}) },
		"wrong order": func(v []logRecord) []logRecord { v[0].lsn = 48; return v },
		"end of log":  func(v []logRecord) []logRecord { v[0].lsn = 80; return v },
		"multi item": func(v []logRecord) []logRecord {
			v[1].freeItems = append(v[1].freeItems, testFreeItem(extentFreeIntent, 8, 32, 3))
			return v
		},
		"swapped":   func(v []logRecord) []logRecord { slices.Reverse(v[1].freeItems); return v },
		"duplicate": func(v []logRecord) []logRecord { return append(v, v[2]) },
		"overlap": func(v []logRecord) []logRecord {
			return append(v, logRecord{lsn: 20, freeItems: [][]byte{testFreeItem(extentFreeIntent, 8, 159, 2)}})
		},
		"another mixed completion": func(v []logRecord) []logRecord {
			v[0].freeItems = append(v[0].freeItems, testFreeItem(extentFreeIntent, 8, 32, 3))
			return slices.Insert(v, 0, logRecord{lsn: 62, freeItems: [][]byte{testFreeItem(extentFreeDone, 8, 32, 3)}})
		},
	} {
		t.Run(name, func(t *testing.T) { check(alter(seq(14, 160, 18)), 0, 0) })
	}
	for i := 0; i < 4; i++ {
		for at := 0; at < 32; at++ {
			v := seq(14, 160, 18)
			items := [][]byte{v[0].freeItems[0], v[1].freeItems[0], v[1].freeItems[1], v[2].freeItems[0]}
			items[i][at] ^= 1
			check(v, 0, 0)
		}
	}
}

func FuzzSharedChunkCommit(f *testing.F) {
	f.Add(testFreeItem(extentFreeDone, 3, 24, 8), testFreeItem(extentFreeIntent, 7, 68, 18), testFreeItem(extentFreeDone, 7, 68, 18))
	f.Add([]byte{}, []byte{1}, []byte{2})
	f.Fuzz(func(t *testing.T, home, other, last []byte) {
		d := &disk{geometry: geometry{agbits: 7, agblocks: 128, ags: 1, blocks: 128}}
		var x deferredChunks
		x.observe(d, logRecord{lsn: 28, freeItems: [][]byte{last}})
		x.observe(d, logRecord{lsn: 19, freeItems: [][]byte{home, other}})
		x.observe(d, logRecord{lsn: 15, freeItems: [][]byte{testFreeItem(extentFreeIntent, 3, 24, 8)}})
		p := x.byBlock[24]
		if p.intent == 0 {
			return
		}
		if p.intent != 15 || p.done != 19 || p.follow != 28 || p.otherLength < 1 || p.otherStart < 0 || p.otherStart > 128-p.otherLength ||
			p.otherStart < 32 && p.otherStart+p.otherLength > 24 || len(other) != 32 || !slices.Equal(home, testFreeItem(extentFreeDone, 3, 24, 8)) {
			t.Fatal(p)
		}
		key := le.Uint64(other[8:])
		if key == 0 || key == 3 || !slices.Equal(other, testFreeItem(extentFreeIntent, key, uint64(p.otherStart), uint32(p.otherLength))) ||
			!slices.Equal(last, testFreeItem(extentFreeDone, key, uint64(p.otherStart), uint32(p.otherLength))) {
			t.Fatal(p)
		}
	})
}
