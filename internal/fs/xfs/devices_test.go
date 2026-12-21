package xfs

import (
	"bytes"
	"context"
	"errors"
	"testing"

	f "github.com/zorrozou/dre/pkg/fsdriver"
)

func TestPendingRetirement(t *testing.T) {
	retired := inode{number: 423, birth: 99341, gen: 10, lsn: 99}
	old := inode{number: 423, birth: 99341, gen: 9, lsn: 37, mode: regular, links: 1, format: extents,
		count: 2, size: 27391, body: bytes.Repeat([]byte{43}, 32)}
	versions := []inode{retired, old}
	live := old
	live.body = append(bytes.Clone(old.body), 7, 8, 9)
	if !pendingRetirement(live, versions, 82) {
		t.Fatal("expected retirement")
	}
	if pendingRetirement(live, versions, 0) || pendingRetirement(live, versions, 100) ||
		pendingRetirement(live, versions[:1], 82) {
		t.Fatal("invalid active window")
	}
	for _, change := range []func(*inode){
		func(i *inode) { i.realtime = true }, func(i *inode) { i.number++ }, func(i *inode) { i.gen++ }, func(i *inode) { i.birth++ },
		func(i *inode) { i.lsn++ }, func(i *inode) { i.links++ }, func(i *inode) { i.format = btree },
		func(i *inode) { i.mode = directory }, func(i *inode) { i.count++ }, func(i *inode) { i.size-- },
		func(i *inode) { i.body = nil }, func(i *inode) { i.body[31]++ }, func(i *inode) { i.body = i.body[:31] },
	} {
		bad := live
		bad.body = bytes.Clone(live.body)
		change(&bad)
		if pendingRetirement(bad, versions, 82) {
			t.Fatal("mismatched preimage accepted")
		}
	}
}

func TestXFSLogMember(t *testing.T) {
	ctx := context.Background()
	view, e := f.ReaderView("side", "v1", bytes.NewReader(bytes.Repeat([]byte{32}, 4096)), 4096, nil)
	if e != nil {
		t.Fatal(e)
	}
	vol, e := f.NewVolume("volume", "v1", []f.Member{{ID: "data", Role: "data", Version: "v0", View: view, Size: 4096},
		{ID: "journal", Role: logRole, Version: "v1", View: view, Size: 4096}})
	if e != nil {
		t.Fatal(e)
	}
	d := disk{geometry: geometry{external: true, block: 512, logblocks: 4}, vol: vol}
	read, e := d.logReader()
	if e != nil {
		t.Fatal(e)
	}
	if b, e := read(ctx, 2047, 1); e != nil || !bytes.Equal(b, []byte{32}) {
		t.Fatal(b, e)
	}
	if _, e := read(ctx, 2047, 2); !errors.Is(e, f.ErrRange) {
		t.Fatal(e)
	}
	if d.overlapsLog(1, 2) {
		t.Fatal("external log masked the data member")
	}
	d.external = false
	if !d.overlapsLog(1, 2) {
		t.Fatal("internal log must be protected")
	}
}
