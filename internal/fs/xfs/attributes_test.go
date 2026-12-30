package xfs

import (
	"bytes"
	"context"
	"errors"
	f "github.com/zorrozou/dre/pkg/fsdriver"
	"hash/crc32"
	"sync"
	"testing"
)

func TestShortUser(t *testing.T) {
	d := disk{m: f.Member{ID: "data", Size: 1024}}
	list := func(entries ...[]byte) attributeFork {
		raw := []byte{0, 0, byte(len(entries)), 0}
		for _, ent := range entries {
			raw = append(raw, ent...)
		}
		be.PutUint16(raw, uint16(len(raw)))
		return attributeFork{start: 512, format: local, raw: raw}
	}
	item := []byte{1, 2, 0, 'k', 0, 7}
	a := list(item, []byte{1, 0, 0, 0xff}, []byte{3, 0, 0, '%', 'F', 'F'})
	a.raw = append(a.raw, 123, 128)
	result, e := d.shortUser(a)
	if e != nil || len(result) != 3 || result[0].name != "xattr.user.k" || result[0].runs[0].Physical != 520 || result[0].size != 2 || len(result[1].runs) != 0 || result[1].name != "xattr.user.%FF" || result[2].name != "xattr.user.%25FF" {
		t.Fatal(result, e)
	}
	for _, flag := range []byte{2, 4, 8} {
		values, e := d.shortUser(list([]byte{1, 2, flag, 'k', 1, 2}, item))
		if e != nil || len(values) != 1 || values[0].runs[0].Physical != 526 {
			t.Fatal(flag, values, e)
		}
	}
	for _, tc := range []attributeFork{
		{format: local, raw: []byte{0, 4, 0}},
		{format: extents, raw: a.raw},
		{format: local, count: 1, raw: a.raw},
		{format: local, start: 1020, raw: a.raw},
		{format: local, raw: []byte{0, 3, 0, 0}},
		{format: local, raw: []byte{0, 8, 0, 0}},
		{format: local, raw: []byte{0, 4, 0, 3}},
		{format: local, raw: []byte{0, 4, 1, 0}},
		list(item, item),
		list(item, []byte{0, 1, 0, 0}),
		list(item, []byte{1, 1, 0, 0, 0}),
		list(item, []byte{1, 4, 0, 'e', 3}),
		list(item, []byte{1, 0, 1, 'e'}),
		list(item, []byte{1, 0, 6, 'e'}),
		list(item, []byte{1, 0, 128, 'e'}),
		list(item, []byte{1, 0, 16, 'e'}),
	} {
		if got, e := d.shortUser(tc); e == nil || len(got) != 0 {
			t.Fatal(tc, got, e)
		}
	}
}

func TestAttributeOrdinal(t *testing.T) {
	const b = 4096
	const n = 132
	raw := make([]byte, b*128)
	h := raw[n*512 : (n+1)*512]
	be.PutUint16(h, 0x494e)
	be.PutUint16(h[2:], regular)
	h[4], h[5], h[82], h[83] = 3, extents, 24, local
	be.PutUint32(h[16:], 1)
	be.PutUint32(h[92:], 22)
	be.PutUint64(h[152:], n)
	copy(h[368:], []byte{0, 14, 2, 0, 1, 1, 0, 'a', '1', 1, 1, 0, 'b', '2'})
	le.PutUint32(h[100:], crc32.Checksum(h, table))
	v, e := f.ReaderView("data", "test", bytes.NewReader(raw), 128*b, nil)
	if e != nil {
		t.Fatal(e)
	}
	open := func() *scanner {
		d := &disk{geometry: geometry{id: "test", block: b, inodeSize: 512, sector: 512, agblocks: 128, blocks: 128, ags: 1, agbits: 7, inobits: 3, inopb: 8, meta: make([]byte, 16)}, m: f.Member{ID: "data", Size: 128 * b, View: v},
			groups: []ag{{filesOK: true, spaceOK: true, system: []region{{16, 24}}, inodes: []chunk{{first: 128, free: ^uint64(1 << 4)}}}}}
		return &scanner{d: d, methods: userAttributes, chunks: []uint64{128}}
	}
	ctx := t.Context()
	first, e := open().Next(ctx, 0, 1)
	if e != nil || first.Done || first.Next != 4<<16|1 || len(first.Objects) != 1 || first.Objects[0].Key.Stream != "xattr.user.a" {
		t.Fatal(first, e)
	}
	second, e := open().Next(ctx, first.Next, 2)
	if e != nil || !second.Done || len(second.Objects) != 1 || second.Objects[0].Key.Stream != "xattr.user.b" {
		t.Fatal(second, e)
	}
	for _, cursor := range []uint64{3<<16 | 1, 4<<16 | 2, 64<<16 | 1, 65 << 16} {
		if _, e := open().Next(ctx, cursor, 2); !errors.Is(e, f.ErrRange) {
			t.Fatal(cursor, e)
		}
	}
	for _, change := range []func(*scanner){
		func(s *scanner) { s.d.groups[0].extents = []region{{16, 17}} },
		func(s *scanner) { s.d.groups[0].inodes[0].free = ^uint64(0) },
		func(s *scanner) { s.d.groups[0].system = nil },
		func(s *scanner) { s.d.quotas[1] = n },
		func(s *scanner) { s.d.rmap = true },
		func(s *scanner) { s.d.groups[0].refUnknown = true },
	} {
		s := open()
		change(s)
		got, e := s.Next(ctx, 0, 3)
		if e != nil || len(got.Objects) != 0 {
			t.Fatal(got, e)
		}
	}
	// Only a matching continuation of this scanner can use a pending
	// list. A failure before a fresh Open cannot lend it any results.
	s := open()
	s.links = map[uint64][]f.Link{n: {{Visibility: f.Visible, Proven: true, Path: "a"}}}
	page, e := s.Next(ctx, 0, 1)
	if e != nil || len(page.Objects) != 1 || s.streams.Load() == nil {
		t.Fatal(e, page)
	}
	page.Objects[0].Links[0].Path = "changed"
	page.Objects[0].Evidence[0].Reason = "changed"
	page.Objects[0].Runs[0].Physical = 0
	more, e := s.Next(ctx, page.Next, 1)
	if e != nil || len(more.Objects) != 1 || more.Objects[0].Links[0].Path != "a" || more.Objects[0].Runs[0].Physical == 0 || more.Objects[0].Evidence[0].Reason == "changed" || s.streams.Load() != nil {
		t.Fatal(e, more)
	}
	// After a seek the unconsumed object must not satisfy a different
	// cursor. Fresh reads are still subject to all ownership checks.
	s = open()
	page, e = s.Next(ctx, 0, 1)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.Next(ctx, page.Next+1, 1); !errors.Is(e, f.ErrRange) || s.streams.Load() != nil {
		t.Fatal(e)
	}
	s.d.groups[0].mapUnknown = true
	if _, e = s.Next(ctx, page.Next, 1); !errors.Is(e, f.ErrRange) {
		t.Fatal(e)
	}
	// Simultaneous reads of this cursor may consume the remainder only
	// once. Every independent scan must produce the same answer.
	s = open()
	page, e = s.Next(ctx, 0, 1)
	if e != nil {
		t.Fatal(e)
	}
	var done sync.WaitGroup
	for i := 0; i < 8; i++ {
		done.Add(1)
		go func() {
			defer done.Done()
			b, e := s.Next(ctx, page.Next, 1)
			if e != nil || len(b.Objects) != 1 || b.Objects[0].Key.Stream != "xattr.user.b" {
				t.Error(e, b)
			}
		}()
	}
	done.Wait()

	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if _, e := open().Next(stopped, 0, 1); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
