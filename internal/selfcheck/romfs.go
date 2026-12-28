package selfcheck

import (
	"bytes"
	"context"
	"encoding/binary"

	c "github.com/zorrozou/dre/internal/contracts"
	"github.com/zorrozou/dre/internal/driver"
	f "github.com/zorrozou/dre/pkg/fsdriver"
)

// Image contains an alias and its target, an empty file, and padding
// outside the declared volume. The body starts at 160.
func Image(body []byte) []byte {
	empty := 160 + (len(body)+15)&^15
	n := empty + 32
	b := make([]byte, n+128)
	put := func(p int, x uint32) { binary.BigEndian.PutUint32(b[p:], x) }
	seal := func(start, size int) {
		var total uint32
		for at := start; at < start+size; at += 4 {
			total += binary.BigEndian.Uint32(b[at:])
		}
		put(start+12, -total)
	}
	copy(b, "-rom1fs-")
	put(8, uint32(n))
	copy(b[16:], "dre")
	node := func(at, mode, target, size int, name string) {
		put(at, uint32(mode))
		put(at+4, uint32(target))
		put(at+8, uint32(size))
		copy(b[at+16:], name)
		seal(at, 32)
	}
	node(32, 64|9, 32, 0, ".")
	node(64, 96, 32, 0, "..")
	node(96, 128, 128, 0, "alias")
	node(128, empty|2, 0, len(body), "member")
	copy(b[160:], body)
	node(empty, 2, 0, 0, "empty")
	seal(0, min(512, n))
	b[n] = 0x71
	return b
}

func romfs(ctx context.Context, reg driver.Registry) (int, string, error) {
	_, ds, e := reg.Resolve([]string{"romfs"})
	if e != nil || len(ds) != 1 {
		return 0, "romfs", c.ErrCorrupt
	}
	d := ds[0].Driver
	payload := []byte("in-memory data")
	b := Image(payload)
	v, e := source(b, 7, nil)
	if e != nil {
		return 0, "romfs", e
	}
	vol, e := volume(v, false)
	if e != nil {
		return 0, "romfs", e
	}
	p, e := d.Probe(ctx, vol)
	if e != nil {
		return 0, "romfs", e
	}
	if !p.Matched || p.BlockSize != 16 {
		return 0, "romfs", c.ErrCorrupt
	}
	s, e := d.Open(ctx, vol, p)
	if e != nil {
		return 0, "romfs", e
	}
	head, e := s.Next(ctx, 0, 1)
	if e != nil {
		return 0, "romfs", e
	}
	if head.Done || head.Next != 1 || len(head.Objects) != 1 {
		return 0, "romfs", c.ErrCorrupt
	}
	x := head.Objects[0]
	if len(x.Links) != 2 || x.Links[0].Path != "alias" || x.Links[1].Path != "member" || x.Size != int64(len(payload)) || len(x.Runs) != 1 || x.Runs[0].Physical != 160 {
		return 0, "romfs", c.ErrCorrupt
	}
	got, ok, e := f.Exact(ctx, v, x.Runs[0].Physical, x.Size)
	if e != nil {
		return 0, "romfs", e
	}
	if !ok || !bytes.Equal(got, payload) {
		return 0, "romfs", c.ErrCorrupt
	}
	s, e = d.Open(ctx, vol, p)
	if e != nil {
		return 1, "romfs", e
	}
	tail, e := s.Next(ctx, head.Next, 1)
	if e != nil {
		return 1, "romfs", e
	}
	if !tail.Done || tail.Next != 2 || len(tail.Objects) != 1 || tail.Objects[0].Size != 0 || len(tail.Objects[0].Runs) != 0 {
		return 1, "romfs", c.ErrCorrupt
	}
	// Damage only the leading checksum. Re-probe on a fresh source.
	b[12] ^= 1
	v, e = source(b, 7, nil)
	if e != nil {
		return 2, "romfs", e
	}
	vol, e = volume(v, false)
	if e != nil {
		return 2, "romfs", e
	}
	p, e = d.Probe(ctx, vol)
	if e != nil {
		return 2, "romfs", e
	}
	if p.Matched {
		return 2, "romfs", c.ErrCorrupt
	}
	return 3, "", nil
}
