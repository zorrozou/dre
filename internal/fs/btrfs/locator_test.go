package btrfs

import (
	"context"
	"errors"
	"io"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestMemberLocator(t *testing.T) {
	ctx := t.Context()
	d := Driver{}
	single := fixture(t, "volume.img")
	east, west := fixture(t, "east"), fixture(t, "west")
	const backup = 64 << 20
	const size = 192 << 20
	try := func(name string, input io.ReaderAt, want int64) {
		t.Helper()
		n, e := d.Locate(ctx, volume(t, input))
		if e != nil || n != want {
			t.Fatalf("%s length %d expected %d, %v", name, n, want, e)
		}
	}
	for _, r := range []io.ReaderAt{single, east, west} {
		try("original", r, size)
	}
	if _, e := d.Locate(ctx, volume(t, east, west)); !errors.Is(e, f.ErrRange) {
		t.Fatal(e)
	}
	stopped, stop := context.WithCancel(ctx)
	stop()
	if _, e := d.Locate(stopped, volume(t, east)); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	// The known-view reader can use a backup. Discovery requires an actual
	// primary header and must not create an extra candidate for a mirror.
	broken := patch(t, single, mainSuper, superBytes, func(b []byte) { b[0] ^= 1 })
	try("primary checksum", broken, 0)
	p, e := d.Probe(ctx, volume(t, broken))
	if e != nil || !p.Matched || p.Unsupported != "" {
		t.Fatal(p, e)
	}
	try("backup checksum", patch(t, single, backup, superBytes, func(b []byte) { b[0] ^= 1 }), size)
	wrong := patch(t, single, backup, superBytes, func(b []byte) { b[267] ^= 1; seal(b) })
	try("backup device UUID conflict", wrong, 0)
	newer := patch(t, single, backup, superBytes, func(b []byte) { le.PutUint64(b[72:], u64(b, 72)+1); seal(b) })
	try("newer backup", newer, 0)
	older := patch(t, single, backup, superBytes, func(b []byte) {
		gen := u64(b, 72) - 1
		le.PutUint64(b[72:], gen)
		le.PutUint64(b[164:], min(gen, u64(b, 164)))
		seal(b)
	})
	try("older backup", older, size)
	// Recompute checksums on both copies so rejection cannot depend on
	// random corruption, bad checksum or a same-generation disagreement.
	for _, tc := range []struct {
		name   string
		change func([]byte)
	}{
		{"member larger than input", func(b []byte) { le.PutUint64(b[209:], size+4096) }},
		{"filesystem smaller than member", func(b []byte) { le.PutUint64(b[112:], size-4096) }},
		{"single device inconsistent total", func(b []byte) { le.PutUint64(b[112:], 2*size) }},
		{"single device ID changed", func(b []byte) { le.PutUint64(b[201:], u64(b, 201)+1000) }},
		{"additional stripe identity", func(b []byte) { le.PutUint64(b[systemStart+17+48:], 111111); b[systemStart+17+48+16] ^= 1 }},
		{"missing space for other devices", func(b []byte) { le.PutUint64(b[136:], 8); le.PutUint64(b[112:], size+4096) }},
		{"member UUID not in bootstrap", func(b []byte) { b[267] ^= 1 }},
		{"false system item", func(b []byte) { b[systemStart+8] ^= 1 }},
		{"unmapped chunk root", func(b []byte) { le.PutUint64(b[88:], 1<<44) }},
		{"stripe outside device", func(b []byte) { le.PutUint64(b[systemStart+17+48+8:], size) }},
		{"primary labelled backup", func(b []byte) { le.PutUint64(b[48:], backup) }},
		{"undeclared checksum", func(b []byte) { le.PutUint16(b[196:], 9) }},
	} {
		var raw io.ReaderAt = single
		for _, at := range []int64{mainSuper, backup} {
			raw = patch(t, raw, at, superBytes, func(b []byte) { tc.change(b); seal(b) })
		}
		try(tc.name, raw, 0)
	}
}
